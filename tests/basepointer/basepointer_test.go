package basepointer

import (
	"io"
	"runtime"
	"runtime/trace"
	"testing"
	"time"
)

//go:generate go run asm.go -out basepointer.s -stubs stub.go

var _ = any(goBlock) // called from assembly

// goBlock does what makes the execution tracer and the block profiler record a
// stack trace.
func goBlock() {
	done := make(chan struct{})
	go func() {
		time.Sleep(time.Millisecond)
		close(done)
	}()
	<-done
}

func TestRestored(t *testing.T) {
	runtime.SetBlockProfileRate(1)
	defer runtime.SetBlockProfileRate(0)
	if err := trace.Start(io.Discard); err != nil {
		t.Skip(err) // already tracing
	}
	defer trace.Stop()
	if got := Restored(0xfff); got != 0x1000 {
		t.Errorf("got %#x; expect 0x1000", got)
	}
}
