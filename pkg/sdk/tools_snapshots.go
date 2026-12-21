package sdk

import (
	"context"
	"encoding/json"
)

func (c *Client) dispatchGetSnapshot(ctx context.Context, raw json.RawMessage) (string, error) {
	id, err := idInput(raw, "snapshot_id")
	if err != nil {
		return "", err
	}
	snap, err := c.GetSnapshot(ctx, id)
	if err != nil {
		return "", err
	}
	return encodeResult(snap)
}

var toolGetSnapshot = ToolDefinition{
	Name:        "haas_get_snapshot",
	Description: "Get details of a saved snapshot, such as its label, size and source environment.",
	InputSchema: schema(map[string]prop{
		"snapshot_id": {Type: "string", Description: "The snapshot ID"},
	}, "snapshot_id"),
}
