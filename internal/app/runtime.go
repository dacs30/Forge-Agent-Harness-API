package app

import (
	"haas/internal/execution"
	"haas/internal/file"
	"haas/internal/job"
	"haas/internal/lifecycle"
	"haas/internal/skill"
	"haas/internal/snapshot"
)

// Runtime is everything that the use cases need from the container engine.
type Runtime interface {
	lifecycle.Runtime
	execution.Runtime
	job.Runtime
	file.Runtime
	skill.Runtime
	snapshot.Runtime
}
