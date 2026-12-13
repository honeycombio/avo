package bytes

import (
	"hash/crc32"
	"testing"

	"golang.org/x/sys/cpu"
)

//go:generate go run asm.go -out bytes.s -stubs stub.go

func TestCRC(t *testing.T) {
	if !cpu.X86.HasSSE42 {
		t.Skip("requires SSE4.2")
	}
	var p [14]byte
	for i := range p {
		p[i] = byte(0x11 * (i + 1))
	}
	want := crc32.Checksum(p[:], crc32.MakeTable(crc32.Castagnoli))
	if got := ^CRC(&p); got != want {
		t.Errorf("got %#x; expect %#x", got, want)
	}
}

func TestHigh(t *testing.T) {
	p := [8]uint64{1 << 8, 2 << 8, 3 << 8, 4 << 8, 5 << 8, 6 << 8, 7 << 8, 8 << 8}
	if got, want := High(0x12345678abcd4321, &p), uint64(36<<8+2*0x43); got != want {
		t.Errorf("got sum %#x; expect %#x", got, want)
	}
	if got, want := p[0], uint64(1<<8+0x64); got != want {
		t.Errorf("stored %#x; expect %#x", got, want)
	}
}
