package test

import (
	"slices"
	"strings"

	"golang.org/x/sys/cpu"
)

// isas is whether the CPU supports each instruction set that can be told.
var isas = map[string]bool{
	"ADX":       cpu.X86.HasADX,
	"AES":       cpu.X86.HasAES,
	"AVX":       cpu.X86.HasAVX,
	"AVX2":      cpu.X86.HasAVX2,
	"BMI":       cpu.X86.HasBMI1,
	"BMI2":      cpu.X86.HasBMI2,
	"CMOV":      true,
	"FMA3":      cpu.X86.HasFMA,
	"MMX+":      true,
	"PCLMULQDQ": cpu.X86.HasPCLMULQDQ,
	"POPCNT":    cpu.X86.HasPOPCNT,
	"SSE":       true,
	"SSE2":      true,
	"SSE3":      cpu.X86.HasSSE3,
	"SSE4.1":    cpu.X86.HasSSE41,
	"SSE4.2":    cpu.X86.HasSSE42,
	"SSSE3":     cpu.X86.HasSSSE3,
}

// avx512 is like isas for instruction sets that need AVX-512, or that extend
// it.
var avx512 = map[string]bool{
	"AVX512F":         cpu.X86.HasAVX512F,
	"AVX512BW":        cpu.X86.HasAVX512BW,
	"AVX512CD":        cpu.X86.HasAVX512CD,
	"AVX512DQ":        cpu.X86.HasAVX512DQ,
	"AVX512VL":        cpu.X86.HasAVX512VL,
	"AVX512BITALG":    cpu.X86.HasAVX512BITALG,
	"AVX512IFMA":      cpu.X86.HasAVX512IFMA,
	"AVX512VBMI":      cpu.X86.HasAVX512VBMI,
	"AVX512VBMI2":     cpu.X86.HasAVX512VBMI2,
	"AVX512VNNI":      cpu.X86.HasAVX512VNNI,
	"AVX512VPOPCNTDQ": cpu.X86.HasAVX512VPOPCNTDQ,
	"GFNI":            cpu.X86.HasAVX512GFNI,
	"VAES":            cpu.X86.HasAVX512VAES,
	"VPCLMULQDQ":      cpu.X86.HasAVX512VPCLMULQDQ,
}

// CPUSupports reports whether the CPU is known to support all the given
// instruction sets, named as in the instruction database. It never is for
// AVX-512; see CPUSupportsAVX512.
func CPUSupports(isa []string) bool {
	return !slices.ContainsFunc(isa, func(s string) bool { return !isas[s] })
}

// CPUSupportsAVX512 is like CPUSupports, but may also report that the CPU supports
// AVX-512 and its extensions.
func CPUSupportsAVX512(isa []string) bool {
	return !slices.ContainsFunc(isa, func(s string) bool { return !isas[s] && !avx512[s] })
}

// Repeatable reports whether an amd64 instruction can run in a test with random
// operands: it has to return, with the same results every time, and only use the
// memory it is given.
func Repeatable(opcode string) bool {
	if slices.Contains([]string{"XGETBV", "XLAT", "CALL", "LEAVEQ", "LEAVEW", "ADJSP", "LDMXCSR", "VLDMXCSR", "STMXCSR", "VSTMXCSR", "CPUID", "SYSCALL", "PCALIGN"}, opcode) {
		return false
	}
	for _, prefix := range []string{
		"J", "RET", "PUSH", "POP", "INT", "UD", "HLT", "CLD", "STD", "PAUSE", // control flow and processor state
		"RDRAND", "RDSEED", "RDTSC", "MONITOR", "MWAIT", "XABORT", "XBEGIN", "XEND", "XTEST",
		"DIV", "IDIV", // may fault
		"VZERO",                                                         // clears registers whether or not they are in use
		"BT", "MASKMOV", "VMASKMOV", "VPMASKMOV", "VGATHER", "VPGATHER", // may access other memory
	} {
		if strings.HasPrefix(opcode, prefix) {
			return false
		}
	}
	return true
}
