package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

func (c *Client) dispatchRegisterSkill(ctx context.Context, raw json.RawMessage) (string, error) {
	var input struct {
		Name  string            `json:"name"`
		Files map[string]string `json:"files"`
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return "", fmt.Errorf("parse input: %w", err)
	}
	archive, err := packSkillInput(input.Name, input.Files)
	if err != nil {
		return "", err
	}
	skill, err := c.RegisterSkill(ctx, input.Name, bytes.NewReader(archive))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Skill registered.\nID: %s\nName: %s\nSize: %d bytes", skill.ID, skill.Name, skill.SizeBytes), nil
}

func (c *Client) dispatchInstallSkill(ctx context.Context, raw json.RawMessage) (string, error) {
	var input struct {
		EnvironmentID string            `json:"environment_id"`
		Name          string            `json:"name"`
		Files         map[string]string `json:"files"`
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return "", fmt.Errorf("parse input: %w", err)
	}
	if err := checkID("environment_id", input.EnvironmentID); err != nil {
		return "", err
	}
	archive, err := packSkillInput(input.Name, input.Files)
	if err != nil {
		return "", err
	}
	if err := c.InstallSkillToEnvironment(ctx, input.EnvironmentID, input.Name, bytes.NewReader(archive)); err != nil {
		return "", err
	}
	return fmt.Sprintf("Skill %s installed in environment %s.", input.Name, input.EnvironmentID), nil
}

func (c *Client) dispatchListSkills(ctx context.Context) (string, error) {
	skills, err := c.ListSkills(ctx)
	if err != nil {
		return "", err
	}
	if len(skills) == 0 {
		return "No skills registered.", nil
	}
	return encodeResult(skills)
}

func (c *Client) dispatchGetSkill(ctx context.Context, raw json.RawMessage) (string, error) {
	id, err := idInput(raw, "skill_id")
	if err != nil {
		return "", err
	}
	skill, err := c.GetSkill(ctx, id)
	if err != nil {
		return "", err
	}
	return encodeResult(skill)
}

func (c *Client) dispatchDeleteSkill(ctx context.Context, raw json.RawMessage) (string, error) {
	id, err := idInput(raw, "skill_id")
	if err != nil {
		return "", err
	}
	if err := c.DeleteSkill(ctx, id); err != nil {
		return "", err
	}
	return fmt.Sprintf("Skill %s deleted.", id), nil
}

func (c *Client) dispatchListInstalledSkills(ctx context.Context, raw json.RawMessage) (string, error) {
	id, err := idInput(raw, "environment_id")
	if err != nil {
		return "", err
	}
	skills, err := c.ListInstalledSkills(ctx, id)
	if err != nil {
		return "", err
	}
	if len(skills) == 0 {
		return "No skills installed in this environment.", nil
	}
	return encodeResult(skills)
}

func packSkillInput(name string, files map[string]string) ([]byte, error) {
	if name == "" {
		return nil, fmt.Errorf("name is required")
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("files is required")
	}
	return PackSkill(files)
}

// idInput extracts a single required resource ID from a tool input.
func idInput(raw json.RawMessage, field string) (string, error) {
	var input map[string]any
	if err := json.Unmarshal(raw, &input); err != nil {
		return "", fmt.Errorf("parse input: %w", err)
	}
	id, _ := input[field].(string)
	return id, checkID(field, id)
}

// checkID rejects missing IDs and IDs that would change the request path. The
// value is chosen by a model, so it must not be able to address another route.
func checkID(field, id string) error {
	if id == "" {
		return fmt.Errorf("%s is required", field)
	}
	if id == "." || id == ".." || strings.ContainsAny(id, `/\?#%`) {
		return fmt.Errorf("invalid %s %q", field, id)
	}
	return nil
}

func encodeResult(v any) (string, error) {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return "", fmt.Errorf("encode response: %w", err)
	}
	return string(data), nil
}

// skillFilesSchema describes the files input shared by the skill upload tools.
const skillFilesSchema = `{
	"type": "object",
	"description": "Skill files as a map of relative path to full text content, e.g. {\"SKILL.md\": \"---\\nname: my-skill\\ndescription: What it does and when to use it\\n---\\nInstructions...\", \"scripts/run.sh\": \"#!/bin/sh\\n...\"}. A top-level SKILL.md is required. Paths are locations inside the skill, not files to read from any machine. Text only; at most 256 files and 5 MiB in total.",
	"additionalProperties": {"type": "string"},
	"required": ["SKILL.md"]
}`

const skillNameSchema = `{
	"type": "string",
	"description": "Skill name, used as its install directory: letters, digits, '.', '_' or '-', starting with a letter or digit, at most 64 characters"
}`

var toolRegisterSkill = ToolDefinition{
	Name:        "haas_register_skill",
	Description: "Register an Agent Skill in the current user's library so it is available to environments created afterwards. Registering an existing name replaces that skill. Environments that already exist are unchanged; use haas_install_skill for those.",
	InputSchema: json.RawMessage(`{"type":"object","properties":{"name":` + skillNameSchema + `,"files":` + skillFilesSchema + `},"required":["name","files"]}`),
}

var toolInstallSkill = ToolDefinition{
	Name:        "haas_install_skill",
	Description: "Install an Agent Skill directly into one running environment without adding it to the library. Use haas_register_skill to make a skill available to future environments.",
	InputSchema: json.RawMessage(`{"type":"object","properties":{"environment_id":{"type":"string","description":"The environment ID"},"name":` + skillNameSchema + `,"files":` + skillFilesSchema + `},"required":["environment_id","name","files"]}`),
}

var toolListSkills = ToolDefinition{
	Name:        "haas_list_skills",
	Description: "List the Agent Skills registered in the current user's library. Use haas_list_installed_skills to see what is present inside an environment.",
	InputSchema: schema(map[string]prop{}),
}

var toolGetSkill = ToolDefinition{
	Name:        "haas_get_skill",
	Description: "Get a registered skill's metadata (name, size, timestamps). File contents are not returned; read them inside an environment that has the skill installed.",
	InputSchema: schema(map[string]prop{
		"skill_id": {Type: "string", Description: "The skill ID (e.g. 'skill_a1b2c3d4e5f6')"},
	}, "skill_id"),
}

var toolDeleteSkill = ToolDefinition{
	Name:        "haas_delete_skill",
	Description: "Delete a skill from the current user's library. Copies already installed in environments are not removed. This cannot be undone.",
	InputSchema: schema(map[string]prop{
		"skill_id": {Type: "string", Description: "The skill ID to delete"},
	}, "skill_id"),
}

var toolListInstalledSkills = ToolDefinition{
	Name:        "haas_list_installed_skills",
	Description: "List the Agent Skills installed inside a container environment, each with its name and description from SKILL.md. Use this to discover which skills are available, then read a skill's SKILL.md (via haas_read_file) to load its full instructions before using it.",
	InputSchema: schema(map[string]prop{
		"environment_id": {Type: "string", Description: "The environment ID"},
	}, "environment_id"),
}
