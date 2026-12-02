package manager

import (
	"context"
	"time"

	"github.com/jeefyang/fnos_daili/internal/cli"
	"github.com/jeefyang/fnos_daili/internal/spec"
	"github.com/jeefyang/fnos_daili/internal/state"
)

// StartTarget starts an installed proxy app and waits for it to report running.
func (s *Service) StartTarget(id string) error {
	t, ok := s.getTarget(id)
	if !ok {
		return errNotFound
	}
	if t.Runtime.State == state.StateRunning {
		return nil
	}
	if t.Runtime.State != state.StateInstalledNotRunning {
		return &spec.Error{Field: "state", Message: "应用尚未安装或状态异常，无法启动"}
	}
	if s.targetBusy(id) {
		return errConflict
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if err := s.cli.Start(ctx, t.Spec.AppName); err != nil {
		_ = s.setState(id, state.StateInstalledNotRunning, err.Error())
		return err
	}
	waitCtx, waitCancel := context.WithTimeout(ctx, waitStartTimeout)
	st, err := s.cli.WaitRunning(waitCtx, t.Spec.AppName)
	waitCancel()
	if err != nil || st != "running" {
		msg := "启动后未进入 running"
		_ = s.setState(id, state.StateInstalledNotRunning, msg)
		return &cli.Error{Code: "not_running", Message: msg}
	}
	return s.setState(id, state.StateRunning, "")
}

// StopTarget stops an installed proxy app.
func (s *Service) StopTarget(id string) error {
	t, ok := s.getTarget(id)
	if !ok {
		return errNotFound
	}
	if t.Runtime.State == state.StateInstalledNotRunning {
		return nil
	}
	if t.Runtime.State != state.StateRunning {
		return &spec.Error{Field: "state", Message: "应用未在运行，无法暂停"}
	}
	if s.targetBusy(id) {
		return errConflict
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if err := s.cli.Stop(ctx, t.Spec.AppName); err != nil {
		return err
	}
	return s.setState(id, state.StateInstalledNotRunning, "")
}

func (s *Service) targetBusy(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.findLocked(id)
	if t == nil {
		return false
	}
	return s.running[id] || (t.Runtime.LastOperation != nil && t.Runtime.LastOperation.Status == state.OpRunning)
}

// SetDesktopHidden toggles the entry's no_display flag. An installed app is
// rebuilt and reinstalled because the entry is baked into the fpk; a draft is
// just saved and picks the flag up on its next install. The returned operation
// id is empty when no reinstall was needed.
func (s *Service) SetDesktopHidden(id string, hidden bool) (string, error) {
	s.mu.Lock()
	t := s.findLocked(id)
	if t == nil {
		s.mu.Unlock()
		return "", errNotFound
	}
	if t.Spec.NoDisplay == hidden {
		s.mu.Unlock()
		return "", nil
	}
	if s.running[id] || (t.Runtime.LastOperation != nil && t.Runtime.LastOperation.Status == state.OpRunning) {
		s.mu.Unlock()
		return "", errConflict
	}
	t.Spec.NoDisplay = hidden
	installed := isInstalledState(t.Runtime.State)
	if installed {
		t.Runtime.NeedsReapply = true
	}
	t.Runtime.UpdatedAt = s.now()
	err := s.saveLocked()
	s.mu.Unlock()
	if err != nil {
		return "", err
	}
	if !installed {
		return "", nil
	}
	return s.Apply(id, "")
}
