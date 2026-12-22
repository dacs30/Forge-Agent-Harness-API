package lifecycle

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path"
	"slices"
	"strings"
	"testing"
	"time"

	"haas/internal/adapters/storage"
	"haas/internal/adapters/storage/memory"
	"haas/internal/environment"
	"haas/internal/skill"
	"haas/internal/snapshot"
	"haas/internal/testkit"
)

func registerSkills(t *testing.T, s storage.Store, userID string, names ...string) {
	t.Helper()
	svc := skill.NewService(environment.NewService(s, testkit.Logger()), s, &testkit.Runtime{}, testkit.Logger(), "/skills", 10<<20)
	for _, name := range names {
		archive := testkit.SkillArchive(t, map[string]string{"SKILL.md": "x"})
		if _, err := svc.Register(t.Context(), "tenant", userID, name, bytes.NewReader(archive)); err != nil {
			t.Fatalf("register %s: %v", name, err)
		}
	}
}

func TestCreate_SkillSelection(t *testing.T) {
	quotaStores(t, func(t *testing.T, s storage.Store) {
		registerSkills(t, s, "user", "alpha", "beta", "gamma")
		registerSkills(t, s, "other", "private")
		if err := s.CreateSnapshot(t.Context(), &snapshot.Snapshot{ID: "snap", UserID: "user", TenantID: "tenant", ImageID: "image", CreatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
		cfg := testConfig()
		cfg.SkillsDir = "/skills"

		for _, tc := range []struct {
			name   string
			skills []string
			want   []string
		}{
			{"nil installs all", nil, []string{"/skills/alpha", "/skills/beta", "/skills/gamma"}},
			{"empty installs none", []string{}, nil},
			{"subset", []string{"gamma", "alpha"}, []string{"/skills/alpha", "/skills/gamma"}},
			{"duplicates install once", []string{"beta", "beta"}, []string{"/skills/beta"}},
		} {
			for source, input := range map[string]CreateRequest{
				"image":    {Image: "alpine", Skills: tc.skills},
				"snapshot": {SnapshotID: "snap", Skills: tc.skills},
			} {
				t.Run(tc.name+"/"+source, func(t *testing.T) {
					mock := &testkit.Runtime{}
					env, err := newService(s, mock, cfg).Create(t.Context(), "tenant", "user", input)
					if err != nil {
						t.Fatal(err)
					}
					if len(env.SkillFailures) != 0 {
						t.Fatalf("unexpected failures: %v", env.SkillFailures)
					}
					slices.Sort(mock.ExtractedArchives)
					if !slices.Equal(mock.ExtractedArchives, tc.want) {
						t.Fatalf("installed %v, want %v", mock.ExtractedArchives, tc.want)
					}
				})
			}
		}
	})
}

// admitCountStore records quota reservations and can fail skill listing or
// archive loading.
type admitCountStore struct {
	storage.Store
	admits     int
	listErr    error
	archiveErr error
}

func (s *admitCountStore) Admit(ctx context.Context, env *environment.Environment, q environment.Quota) error {
	s.admits++
	return s.Store.Admit(ctx, env, q)
}

func (s *admitCountStore) ListSkills(ctx context.Context, userID string) ([]*skill.Skill, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	return s.Store.ListSkills(ctx, userID)
}

func (s *admitCountStore) GetSkillArchive(ctx context.Context, id, userID string) ([]byte, error) {
	if s.archiveErr != nil {
		return nil, s.archiveErr
	}
	return s.Store.GetSkillArchive(ctx, id, userID)
}

func TestCreate_SkillSelectionRejectedBeforeProvisioning(t *testing.T) {
	quotaStores(t, func(t *testing.T, base storage.Store) {
		registerSkills(t, base, "user", "alpha")
		registerSkills(t, base, "other", "private")

		for _, tc := range []struct {
			name    string
			userID  string
			skills  []string
			listErr error
			wantErr error
			wantMsg string
		}{
			{"unknown", "user", []string{"alpha", "missing", "missing"}, nil, skill.ErrUnknown, `unknown skills: ["missing"]`},
			{"other user's", "user", []string{"private"}, nil, skill.ErrUnknown, `unknown skills: ["private"]`},
			{"unscoped caller", "", []string{"private"}, nil, skill.ErrUnknown, `unknown skills: ["private"]`},
			{"empty name", "user", []string{""}, nil, skill.ErrUnknown, `unknown skills: [""]`},
			{"store failure", "user", []string{"alpha"}, errors.New("db down"), skill.ErrList, ""},
		} {
			t.Run(tc.name, func(t *testing.T) {
				s := &admitCountStore{Store: base, listErr: tc.listErr}
				mock := &testkit.Runtime{CreateContainerFn: func(context.Context, *environment.Environment) (string, error) {
					t.Error("container created")
					return "", nil
				}}
				_, err := newService(s, mock, testConfig()).Create(t.Context(), "tenant", tc.userID,
					CreateRequest{Image: "alpine", Skills: tc.skills})
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("got %v, want %v", err, tc.wantErr)
				}
				if tc.wantMsg != "" && err.Error() != tc.wantMsg {
					t.Fatalf("message %q, want %q", err, tc.wantMsg)
				}
				if s.admits != 0 {
					t.Fatal("quota was reserved")
				}
			})
		}
	})
}

func TestCreate_ReportsSkillFailures(t *testing.T) {
	secret := errors.New("secret internal detail")
	for _, tc := range []struct {
		name                string
		skills              []string
		listErr, archiveErr error
		want                []skill.Failure
		wantAttempts        int
	}{
		{"default partial", nil, nil, nil, []skill.Failure{{Name: "beta", Reason: "failed to install skill into container"}}, 2},
		{"explicit partial", []string{"beta", "alpha"}, nil, nil, []skill.Failure{{Name: "beta", Reason: "failed to install skill into container"}}, 2},
		{"archive", []string{"alpha"}, nil, secret, []skill.Failure{{Name: "alpha", Reason: "failed to load skill archive"}}, 0},
		{"default list", nil, secret, nil, []skill.Failure{{Reason: "failed to list registered skills; none were installed"}}, 0},
		{"none needs no listing", []string{}, secret, nil, nil, 0},
	} {
		// A failed status update without quotas still returns the environment,
		// so it must still carry the failures.
		for _, updateFails := range []bool{false, true} {
			t.Run(tc.name, func(t *testing.T) {
				mem := memory.New(time.Hour, time.Hour)
				registerSkills(t, mem, "user", "alpha", "beta")
				var s storage.Store = &admitCountStore{Store: mem, listErr: tc.listErr, archiveErr: tc.archiveErr}
				if updateFails {
					s = &updateFailStore{Store: s}
				}
				mock := &testkit.Runtime{ExtractArchiveFn: func(_ context.Context, _, dir string, _ io.Reader) error {
					if path.Base(dir) == "beta" {
						return secret
					}
					return nil
				}}
				env, err := newService(s, mock, testConfig()).Create(t.Context(), "tenant", "user",
					CreateRequest{Image: "alpine", Skills: tc.skills})
				if err != nil {
					t.Fatal(err)
				}
				if env.Status != environment.StatusRunning || !slices.Equal(env.SkillFailures, tc.want) {
					t.Fatalf("status %s, failures %+v, want %+v", env.Status, env.SkillFailures, tc.want)
				}
				if len(mock.ExtractedArchives) != tc.wantAttempts {
					t.Fatalf("attempted %v, want %d", mock.ExtractedArchives, tc.wantAttempts)
				}
				for _, f := range env.SkillFailures {
					if strings.Contains(f.Reason, "secret") {
						t.Fatalf("reason leaks internal error: %q", f.Reason)
					}
				}
			})
		}
	}
}
