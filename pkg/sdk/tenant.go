package sdk

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"haas/pkg/apitypes"
)

// The ListTenant* methods return resources across every end-user under the API
// key. The server ignores ForUser scoping on these routes, so call them from
// trusted service-owner code only. They are deliberately not available through
// Tools and Dispatch.

// ListTenantEnvironments returns all environments across every end-user.
func (c *Client) ListTenantEnvironments(ctx context.Context) ([]*apitypes.Environment, error) {
	var out []*apitypes.Environment
	if err := c.getJSON(ctx, "/v1/tenant/environments", &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ListTenantSnapshots returns all snapshots across every end-user.
func (c *Client) ListTenantSnapshots(ctx context.Context) ([]*apitypes.Snapshot, error) {
	var out []*apitypes.Snapshot
	if err := c.getJSON(ctx, "/v1/tenant/snapshots", &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ListTenantSkills returns all registered skills across every end-user.
func (c *Client) ListTenantSkills(ctx context.Context) ([]*apitypes.Skill, error) {
	var out []*apitypes.Skill
	if err := c.getJSON(ctx, "/v1/tenant/skills", &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) getJSON(ctx context.Context, path string, out any) error {
	resp, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return readAPIError(resp)
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}
