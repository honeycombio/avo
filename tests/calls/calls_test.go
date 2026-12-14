package calls

import (
	"runtime"
	"testing"
)

//go:generate go run asm.go -arch amd64,arm64 -out calls.s -stubs stub.go

// What a function does before it returns.
const (
	nothing = iota
	collect
	grow
)

func disturb(how int) {
	switch how {
	case collect:
		runtime.GC() //nolint:revive // the point of the test
	case grow:
		useStack(200)
	}
}

//go:noinline
func useStack(n int) byte {
	var b [1024]byte
	b[n] = byte(n)
	if n == 0 {
		return 0
	}
	return useStack(n-1) + b[n]
}

var _ = []any{goAdd, goIncrement, goCollect} // called from assembly

func goAdd(x uint64, how int) uint64 {
	disturb(how)
	return x + 1
}

func goIncrement(p *uint64, how int) {
	disturb(how)
	*p++
}

func TestCallInternal(t *testing.T) {
	if got := CallInternal(5); got != 16 {
		t.Errorf("CallInternal(5) = %d; expect 16", got)
	}
}

func TestAddNext(t *testing.T) {
	for _, first := range []uint64{1, 0} {
		x := [13]uint64{1, 2, 4, 8, 16, 32, 64, 128, 256, 512, 1024, 2048, 4096}
		AddNext(&x, first == 0)
		want := [13]uint64{first + 2, 6, 12, 24, 48, 96, 192, 384, 768, 1536, 3072, 6144, 4096 + first}
		if x != want {
			t.Errorf("got %d; expect %d", x, want)
		}
	}
}

func TestAddOrTail(t *testing.T) {
	for how := nothing; how <= grow; how++ {
		for _, c := range []struct{ x, want uint64 }{{0, 7}, {1, 3}, {50, 101}} {
			done := make(chan uint64)
			go func() { done <- AddOrTail(c.x, how) }() // on a small stack
			if got := <-done; got != c.want {
				t.Errorf("AddOrTail(%d, %d) = %d; expect %d", c.x, how, got, c.want)
			}
		}
	}
}

func TestTailInternal(t *testing.T) {
	var got uint64
	if TailInternal(&got, 5); got != 25 {
		t.Errorf("got %d; expect 25", got)
	}
}

func goCollect() {
	disturb(collect)
	disturb(grow)
}

// onNewStack runs f on a new goroutine, whose stack is small.
func onNewStack(f func()) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		f()
	}()
	<-done
}

func TestCallGo(t *testing.T) {
	for _, how := range []int{nothing, collect, grow} {
		onNewStack(func() {
			if got := CallGo(5, how); got != 11 {
				t.Errorf("CallGo(5, %d) = %d; expect 11", how, got)
			}
		})
		onNewStack(func() {
			var onStack uint64
			CallGoPointer(&onStack, how)
			if onStack != 101 {
				t.Errorf("CallGoPointer(_, %d) set %d; expect 101", how, onStack)
			}
		})
	}
	onNewStack(CallGoNoLocals)
}
