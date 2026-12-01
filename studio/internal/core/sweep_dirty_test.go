package core

import "testing"

func TestSweepPausesOnDirtyHostLockInsteadOfFailingTheRest(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	f := newFakeSweepTarget()
	f.runErr[2000] = Err("dirty_service_requires_bound_recovery")
	rec := sweepRunnerRecord("dirty", 1000, 2000, 3000)
	waitSweepDone(t, startFakeSweep(t, env.s, f, rec))
	got, _ := env.s.LoadSweep("dirty")
	if got.State != SweepStateInterrupted || got.Items[0].Status != SweepItemDone {
		t.Fatalf("state %s items %+v", got.State, got.Items)
	}
	for _, it := range got.Items[1:] {
		if it.Status != SweepItemPending || it.Error != nil {
			t.Fatalf("blocked and later items should wait for Continue: %+v", it)
		}
	}
}

func TestSweepCancelDuringDirtyItemStopIsCancelled(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	f := newFakeSweepTarget()
	f.runErr[1000] = Err("dirty_service_requires_bound_recovery")
	f.onStop = func() { _ = env.s.CancelSweep("dirtycancel") }
	waitSweepDone(t, startFakeSweep(t, env.s, f, sweepRunnerRecord("dirtycancel", 1000, 2000)))
	got, _ := env.s.LoadSweep("dirtycancel")
	if got.State != SweepStateCancelled {
		t.Fatalf("cancel during a dirty item's stop must stay cancelled: %+v", got)
	}
}
