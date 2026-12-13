package issue479

import (
	"testing"

	"golang.org/x/sys/cpu"
)

//go:generate go run asm.go -out issue479.s -stubs stub.go

func TestGather(t *testing.T) {
	if !cpu.X86.HasAVX2 {
		t.Skip("requires AVX2")
	}
	var table [256]uint32
	var idx, got, want [32][8]uint32
	for i := range table {
		table[i] = uint32(i*i + 1)
	}
	for i := range idx {
		for j := range idx[i] {
			idx[i][j] = uint32(i*37+j*11) % 256
			want[i][j] = table[idx[i][j]]
		}
	}
	Gather(&table, &idx, &got)
	if got != want {
		t.Errorf("got %v; want %v", got, want)
	}
}
