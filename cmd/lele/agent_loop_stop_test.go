package main

import (
	"runtime"
	"testing"
)

func TestRunAgentSessionStopsTheLoopWhenTheRunReturns(t *testing.T) {
	preserveWorkingDir(t)
	newAgentRunTestConfigDir(t)

	runOnce := func() {
		stdout, stderr, code := runAgentCommandForTest("", "-m", "/status")
		if code != 0 {
			t.Fatalf("lele agent -m /status exited %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
		}
	}

	runOnce()
	runtime.GC()
	before := runtime.NumGoroutine()

	for i := 0; i < 10; i++ {
		runOnce()
	}

	runtime.GC()
	if grew := runtime.NumGoroutine() - before; grew > 5 {
		t.Fatalf("goroutines grew by %d across 10 completed runs: the agent loop outlives the run", grew)
	}
}
