package environment

import (
	"sync"
	"time"
)

// Activity tracks commands in progress. They belong to the attached server process, not persistent state.
// A restart must never leave a permanent idle exemption.
type Activity struct {
	mu       sync.Mutex
	commands map[string]int
	reaping  map[string]bool
}

// BeginCommand protects an environment from idle expiry until the returned
// function is called. It returns nil if the environment is being removed.
func (a *Activity) BeginCommand(id string) func() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.reaping[id] {
		return nil
	}
	if a.commands == nil {
		a.commands = make(map[string]int)
	}
	a.commands[id]++
	return func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.commands[id]--
		if a.commands[id] == 0 {
			delete(a.commands, id)
		}
	}
}

func (a *Activity) protected(env *Environment) bool {
	return a.commands[env.ID] > 0 && time.Now().Before(env.ExpiresAt)
}

// FilterIdle drops environments with commands in progress.
func (a *Activity) FilterIdle(rows []*Environment) []*Environment {
	a.mu.Lock()
	defer a.mu.Unlock()
	result := rows[:0]
	for _, env := range rows {
		if !a.protected(env) {
			result = append(result, env)
		}
	}
	return result
}

// ClaimExpiry closes the race between listing candidates and stopping Docker.
// New commands are excluded while the reaper rechecks the row and removes it.
// It returns nil if a command is in progress.
func (a *Activity) ClaimExpiry(env *Environment) func() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.protected(env) || a.reaping[env.ID] {
		return nil
	}
	if a.reaping == nil {
		a.reaping = make(map[string]bool)
	}
	a.reaping[env.ID] = true
	return func() { a.mu.Lock(); defer a.mu.Unlock(); delete(a.reaping, env.ID) }
}
