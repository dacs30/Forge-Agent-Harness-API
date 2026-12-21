//go:build integration

package integration

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/docker/docker/client"
)

func TestNetworkPolicy(t *testing.T) {
	router := setupServer(t)
	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cli.Close() }()
	for policy, mode := range map[string]string{"none": "none", "full": "bridge", "egress-limited": ""} {
		t.Run(policy, func(t *testing.T) {
			body := fmt.Sprintf(`{"image":"alpine:latest","network_policy":%q}`, policy)
			req := authReq(http.MethodPost, "/v1/environments/", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			if w.Code == http.StatusCreated {
				var env struct{ ID string }
				if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil || env.ID == "" {
					t.Fatalf("bad create response: %s", w.Body.String())
				}
				t.Cleanup(func() {
					res := httptest.NewRecorder()
					router.ServeHTTP(res, authReq(http.MethodDelete, "/v1/environments/"+env.ID, nil))
					if res.Code != http.StatusNoContent {
						t.Errorf("cleanup: %d", res.Code)
					}
				})
				info, err := cli.ContainerInspect(t.Context(), "haas-"+env.ID)
				if err != nil {
					t.Fatal(err)
				}
				if mode == "" || string(info.HostConfig.NetworkMode) != mode {
					t.Fatalf("unexpected Docker mode %q for %s", info.HostConfig.NetworkMode, policy)
				}
			} else if mode != "" || w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "egress-limited") {
				t.Fatalf("create: %d %s", w.Code, w.Body.String())
			}
		})
	}
}
