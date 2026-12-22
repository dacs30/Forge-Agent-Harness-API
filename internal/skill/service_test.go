package skill_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"haas/internal/adapters/storage/memory"
	"haas/internal/engine"
	"haas/internal/environment"
	"haas/internal/file"
	"haas/internal/skill"
	"haas/internal/store"
	"haas/internal/testkit"
)

func newTestSkillService(s store.Store, e engine.Engine) *skill.Service {
	return skill.NewService(environment.NewService(s, testkit.Logger()), s, e, testkit.Logger(), "/root/.claude/skills", 10<<20)
}

func TestSkillService_RegisterAndList(t *testing.T) {
	ctx := context.Background()
	mem := memory.New(10*time.Minute, 60*time.Minute)
	svc := newTestSkillService(mem, &engine.MockEngine{})

	archive := testkit.SkillArchive(t, map[string]string{
		"SKILL.md":      "# my skill",
		"scripts/go.sh": "echo hi",
	})

	skill, err := svc.Register(ctx, "tenant", "user", "my-skill", bytes.NewReader(archive))
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	if skill.Name != "my-skill" || skill.UserID != "user" {
		t.Fatalf("unexpected skill: %+v", skill)
	}
	if skill.SizeBytes == 0 {
		t.Fatalf("expected non-zero size")
	}

	skills, err := svc.List(ctx, "user")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(skills) != 1 {
		t.Fatalf("expected 1 skill, got %d", len(skills))
	}
}

func TestSkillService_RegisterRejectsMissingManifest(t *testing.T) {
	ctx := context.Background()
	svc := newTestSkillService(memory.New(time.Minute, time.Minute), &engine.MockEngine{})

	archive := testkit.SkillArchive(t, map[string]string{"readme.txt": "no manifest here"})
	_, err := svc.Register(ctx, "tenant", "user", "bad", bytes.NewReader(archive))
	if !errors.Is(err, skill.ErrMissingManifest) {
		t.Fatalf("expected skill.ErrMissingManifest, got %v", err)
	}
}

func TestSkillService_RegisterRejectsBadName(t *testing.T) {
	ctx := context.Background()
	svc := newTestSkillService(memory.New(time.Minute, time.Minute), &engine.MockEngine{})
	archive := testkit.SkillArchive(t, map[string]string{"SKILL.md": "x"})

	for _, name := range []string{"", "../escape", "has/slash", "bad name"} {
		_, err := svc.Register(ctx, "tenant", "user", name, bytes.NewReader(archive))
		if err == nil {
			t.Fatalf("expected error for name %q", name)
		}
	}
}

func TestSkillService_RegisterRejectsNonGzip(t *testing.T) {
	ctx := context.Background()
	svc := newTestSkillService(memory.New(time.Minute, time.Minute), &engine.MockEngine{})

	_, err := svc.Register(ctx, "tenant", "user", "plain", bytes.NewReader([]byte("not a gzip")))
	if !errors.Is(err, skill.ErrInvalidArchive) {
		t.Fatalf("expected skill.ErrInvalidArchive, got %v", err)
	}
}

func TestSkillService_RegisterRejectsTraversalEntry(t *testing.T) {
	ctx := context.Background()
	svc := newTestSkillService(memory.New(time.Minute, time.Minute), &engine.MockEngine{})

	archive := testkit.SkillArchive(t, map[string]string{
		"SKILL.md":       "x",
		"../../etc/evil": "pwned",
	})
	_, err := svc.Register(ctx, "tenant", "user", "evil", bytes.NewReader(archive))
	if !errors.Is(err, skill.ErrInvalidArchive) {
		t.Fatalf("expected skill.ErrInvalidArchive, got %v", err)
	}
}

func TestSkillService_UpsertReplacesByName(t *testing.T) {
	ctx := context.Background()
	mem := memory.New(time.Minute, time.Minute)
	svc := newTestSkillService(mem, &engine.MockEngine{})

	a1 := testkit.SkillArchive(t, map[string]string{"SKILL.md": "v1"})
	first, err := svc.Register(ctx, "tenant", "user", "dup", bytes.NewReader(a1))
	if err != nil {
		t.Fatalf("register v1: %v", err)
	}

	a2 := testkit.SkillArchive(t, map[string]string{"SKILL.md": "v2 longer content"})
	second, err := svc.Register(ctx, "tenant", "user", "dup", bytes.NewReader(a2))
	if err != nil {
		t.Fatalf("register v2: %v", err)
	}

	if first.ID != second.ID {
		t.Fatalf("expected stable ID across upsert, got %q then %q", first.ID, second.ID)
	}
	skills, _ := svc.List(ctx, "user")
	if len(skills) != 1 {
		t.Fatalf("expected 1 skill after upsert, got %d", len(skills))
	}
}

func TestSkillService_InstallToEnvironment(t *testing.T) {
	ctx := context.Background()
	mem := memory.New(time.Minute, time.Minute)
	testkit.RunningEnvironment(t, mem, "env_test", "tenant", "user")

	mock := &engine.MockEngine{}
	svc := newTestSkillService(mem, mock)

	archive := testkit.SkillArchive(t, map[string]string{"SKILL.md": "x"})
	if err := svc.Install(ctx, "env_test", "user", "adhoc", bytes.NewReader(archive)); err != nil {
		t.Fatalf("install: %v", err)
	}

	if len(mock.ExtractedArchives) != 1 || mock.ExtractedArchives[0] != "/root/.claude/skills/adhoc" {
		t.Fatalf("expected extract into skill dir, got %v", mock.ExtractedArchives)
	}
}

func TestSkillService_ListInstalledSkills(t *testing.T) {
	ctx := context.Background()
	mem := memory.New(time.Minute, time.Minute)
	testkit.RunningEnvironment(t, mem, "env_test", "tenant", "user")

	manifests := map[string]string{
		"/root/.claude/skills/pdf-tools/SKILL.md": "---\nname: pdf-tools\ndescription: Work with PDF files\n---\n# body",
		"/root/.claude/skills/no-name/SKILL.md":   "---\ndescription: nameless skill\n---\n",
	}
	mock := &engine.MockEngine{
		ListFilesFn: func(_ context.Context, _, path string) ([]file.Info, error) {
			if path != "/root/.claude/skills" {
				return nil, nil
			}
			return []file.Info{
				{Name: "pdf-tools", IsDir: true},
				{Name: "no-name", IsDir: true},
				{Name: "loose.txt", IsDir: false}, // not a directory → skipped
			}, nil
		},
		ReadFileFn: func(_ context.Context, _, path string) (io.ReadCloser, error) {
			content, ok := manifests[path]
			if !ok {
				return nil, errors.New("no such file")
			}
			return io.NopCloser(strings.NewReader(content)), nil
		},
	}
	svc := newTestSkillService(mem, mock)

	skills, err := svc.ListInstalled(ctx, "env_test", "user")
	if err != nil {
		t.Fatalf("list installed: %v", err)
	}
	if len(skills) != 2 {
		t.Fatalf("expected 2 installed skills, got %d (%+v)", len(skills), skills)
	}

	byName := map[string]skill.Installed{}
	for _, s := range skills {
		byName[s.Name] = s
	}
	if byName["pdf-tools"].Description != "Work with PDF files" {
		t.Fatalf("unexpected pdf-tools: %+v", byName["pdf-tools"])
	}
	if byName["pdf-tools"].Path != "/root/.claude/skills/pdf-tools" {
		t.Fatalf("unexpected path: %q", byName["pdf-tools"].Path)
	}
	// Falls back to the directory name when frontmatter has no name.
	if _, ok := byName["no-name"]; !ok {
		t.Fatalf("expected fallback to dir name 'no-name', got %+v", skills)
	}
}

func TestSkillService_ListInstalledSkills_EmptyWhenDirMissing(t *testing.T) {
	ctx := context.Background()
	mem := memory.New(time.Minute, time.Minute)
	testkit.RunningEnvironment(t, mem, "env_test", "tenant", "user")

	mock := &engine.MockEngine{
		ListFilesFn: func(context.Context, string, string) ([]file.Info, error) {
			return nil, errors.New("no such directory")
		},
	}
	svc := newTestSkillService(mem, mock)

	skills, err := svc.ListInstalled(ctx, "env_test", "user")
	if err != nil {
		t.Fatalf("expected no error when dir missing, got %v", err)
	}
	if len(skills) != 0 {
		t.Fatalf("expected empty list, got %d", len(skills))
	}
}

func TestSkillService_InstallToEnvironment_RequiresRunning(t *testing.T) {
	ctx := context.Background()
	mem := memory.New(time.Minute, time.Minute)
	// not seeded => not found
	svc := newTestSkillService(mem, &engine.MockEngine{})

	archive := testkit.SkillArchive(t, map[string]string{"SKILL.md": "x"})
	err := svc.Install(ctx, "missing", "user", "adhoc", bytes.NewReader(archive))
	if !errors.Is(err, environment.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestSkillService_ListInstalledSkills_IsBounded(t *testing.T) {
	mem := memory.New(time.Minute, time.Minute)
	testkit.RunningEnvironment(t, mem, "env_test", "tenant", "user")
	mock := &engine.MockEngine{
		ListFilesFn: func(context.Context, string, string) ([]file.Info, error) {
			entries := make([]file.Info, skill.MaxInstalledSkills+5)
			for i := range entries {
				entries[i] = file.Info{Name: "skill", IsDir: true}
			}
			return entries, nil
		},
		ReadFileFn: func(context.Context, string, string) (io.ReadCloser, error) {
			// The description never ends within the part that is read.
			return io.NopCloser(io.MultiReader(strings.NewReader("---\ndescription: "), strings.NewReader(strings.Repeat("x", 2*skill.MaxFrontmatterBytes)+"\n---\n"))), nil
		},
	}
	skills, err := newTestSkillService(mem, mock).ListInstalled(t.Context(), "env_test", "user")
	if err != nil || len(skills) != skill.MaxInstalledSkills {
		t.Fatalf("got %d skills, %v", len(skills), err)
	}
	if skills[0].Name != "skill" || skills[0].Description != "" {
		t.Fatalf("oversized frontmatter was used: %d bytes", len(skills[0].Description))
	}
}
