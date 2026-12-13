package issue128

import (
	"testing"

	"golang.org/x/sys/cpu"
)

//go:generate go run asm.go -out issue128.s -stubs stub.go

func TestUpper(t *testing.T) {
	if !cpu.X86.HasAVX {
		t.Skip("require AVX")
	}
	for _, c := range []struct {
		name string
		f    func(a *[32]byte, b, c *[16]byte)
	}{
		{"Upper", Upper},
		{"UpperNative", UpperNative},
	} {
		t.Run(c.name, func(t *testing.T) {
			var a, want [32]byte
			var b, out [16]byte
			for i := range a {
				a[i] = byte(100 + i)
			}
			for i := range b {
				b[i] = byte(1 + i)
			}
			want = a
			copy(want[:], b[:])
			c.f(&a, &b, &out)
			if a != want {
				t.Errorf("a = %v; expect %v", a, want)
			}
			if out != b {
				t.Errorf("c = %v; expect %v", out, b)
			}
		})
	}
}
