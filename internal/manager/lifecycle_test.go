package manager

import (
	"testing"
	"time"

	"github.com/jeefyang/fnos_daili/internal/state"
)

func waitOperationDone(t *testing.T, s *Service, id string) state.Operation {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if op, ok := s.Operation(id); ok && op.Status != state.OpRunning {
			return op
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("operation did not finish")
	return state.Operation{}
}

func TestStartStopTarget(t *testing.T) {
	s, fake := newTestService(t)
	got, err := s.Create(input())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.setState(got.Spec.ID, state.StateInstalledNotRunning, ""); err != nil {
		t.Fatal(err)
	}
	fake.apps[got.Spec.AppName] = "stopped"

	if err := s.StartTarget(got.Spec.ID); err != nil {
		t.Fatal(err)
	}
	if fake.apps[got.Spec.AppName] != "running" {
		t.Fatalf("cli state = %q", fake.apps[got.Spec.AppName])
	}
	if rt := s.getTargetForTest(t, got.Spec.ID); rt.Runtime.State != state.StateRunning {
		t.Fatalf("runtime state = %q", rt.Runtime.State)
	}

	if err := s.StopTarget(got.Spec.ID); err != nil {
		t.Fatal(err)
	}
	if fake.apps[got.Spec.AppName] != "stopped" {
		t.Fatalf("cli state = %q", fake.apps[got.Spec.AppName])
	}
	if rt := s.getTargetForTest(t, got.Spec.ID); rt.Runtime.State != state.StateInstalledNotRunning {
		t.Fatalf("runtime state = %q", rt.Runtime.State)
	}
}

func (s *Service) getTargetForTest(t *testing.T, id string) state.Target {
	t.Helper()
	got, ok := s.getTarget(id)
	if !ok {
		t.Fatalf("target %s not found", id)
	}
	return got
}

func TestSetDesktopHiddenReapplies(t *testing.T) {
	s, fake := newTestService(t)
	got, err := s.Create(input())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.setState(got.Spec.ID, state.StateRunning, ""); err != nil {
		t.Fatal(err)
	}
	fake.apps[got.Spec.AppName] = "running"

	opID, err := s.SetDesktopHidden(got.Spec.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if opID == "" {
		t.Fatal("no operation for an installed app")
	}
	op := waitOperationDone(t, s, opID)
	if op.Status != state.OpSucceeded {
		t.Fatalf("operation = %+v", op)
	}
	cur := s.getTargetForTest(t, got.Spec.ID)
	if !cur.Spec.NoDisplay {
		t.Fatal("no_display was not persisted")
	}
	if cur.Runtime.NeedsReapply {
		t.Fatal("needs_reapply should be cleared after the reinstall")
	}
}
