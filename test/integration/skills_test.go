//go:build integration

package integration

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"testing"

	"haas/pkg/apitypes"
	"haas/pkg/sdk"
)

func TestSelectiveSkills(t *testing.T) {
	srv := httptest.NewServer(setupServer(t))
	defer srv.Close()
	client := sdk.New(srv.URL, integrationAPIKey)

	for _, name := range []string{"alpha", "beta"} {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gz)
		content := []byte("---\nname: " + name + "\n---\n")
		if err := tw.WriteHeader(&tar.Header{Name: "SKILL.md", Mode: 0644, Size: int64(len(content))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(content); err != nil {
			t.Fatal(err)
		}
		tw.Close()
		gz.Close()
		if _, err := client.RegisterSkill(t.Context(), name, &buf); err != nil {
			t.Fatal(err)
		}
	}

	for _, tc := range []struct {
		skills string
		want   []string
	}{
		{`null`, []string{"alpha", "beta"}},
		{`[]`, nil},
		{`["beta"]`, []string{"beta"}},
	} {
		t.Run(tc.skills, func(t *testing.T) {
			req := apitypes.CreateEnvironmentRequest{Image: "alpine:latest", CPU: 0.5, MemoryMB: 256}
			if err := json.Unmarshal([]byte(tc.skills), &req.Skills); err != nil {
				t.Fatal(err)
			}
			env, err := client.CreateEnvironment(t.Context(), req)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := client.DestroyEnvironment(t.Context(), env.ID); err != nil {
					t.Error(err)
				}
			}()
			if len(env.SkillFailures) != 0 {
				t.Fatalf("skill failures: %+v", env.SkillFailures)
			}
			installed, err := client.ListInstalledSkills(t.Context(), env.ID)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, skill := range installed {
				got = append(got, skill.Name)
			}
			slices.Sort(got)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("installed %v, want %v", got, tc.want)
			}
		})
	}

	_, err := client.CreateEnvironment(t.Context(), apitypes.CreateEnvironmentRequest{Image: "alpine:latest", Skills: []string{"missing"}})
	if err == nil || err.Error() != `unknown skills: ["missing"]` {
		t.Fatalf("unknown skill: %v", err)
	}
}
