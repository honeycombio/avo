// Package arm64interp checks the EXPERIMENTAL arm64 lowering printer against an
// interpreter. It generates random straight-line amd64 functions, prints them
// as arm64, and runs both: the amd64 instructions with a model of x86 and the
// printed text with a model of arm64. The results must agree.
//
// It needs no arm64 machine or emulator, unlike package arm64fuzz, which runs
// programs on real machines but has to be run by hand. The cost is that both
// models are written here, so a misreading of an instruction set could be in
// both, and that only straight-line code with a few kinds of instruction is
// covered: no branches, labels, calls or memory except stack slots. Package
// arm64fuzz covers the rest.
package arm64interp
