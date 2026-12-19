# Changelog

Releases up to v0.6.0 are those of [`mmcloughlin/avo`](https://github.com/mmcloughlin/avo/releases).

## v0.7.3 (2026-12-19)

Fixes how the passes and the `ARM64` printer treat calls to `·g<ABI0>(SB)`, and makes `ARM64` output smaller where a register is copied and then used in arithmetic. There is no new API. `ARM64` output of some generators changes, and one that printed arm64 text before may now fail with an error (see Fixed).

### Fixed

* A call or jump to `·g<ABI0>(SB)` or `·g<ABI0>+0(SB)` was not matched with the function `g` of the file by the passes, which looked up `g<ABI0>`. With `NoRegisterArguments`, a `g` that reads AX on entry was not detected, and a valid call of a leaf was rejected after a write to BP or in a function with locals. Bare `g<ABI0>(SB)` and `g<ABIInternal>(SB)` still match the function declared with exactly that name. (#46)
* On arm64, when the printer replaces a function by its generic or BMI2 twin, it now checks calls to it against the twin: a register argument that the twin reads is an error with `NoRegisterArguments`, and for a caller with locals, the twin must be a `NOSPLIT` leaf, or the caller must use `NoLocalPointers`. Until now only the function that was named was checked. A generator that printed arm64 text before may now fail with an error. (#46)
* A register argument is now kept live on entry when pruning a self-move such as `MOVQ AX, v` removes the first instruction. (#46)

### Changed

* `ARM64` output is smaller where amd64 code copies a register and then applies `ADDQ`, `SUBQ`, `ANDQ`, `ORQ` or `XORQ` (or the 32-bit forms) to the copy: the pair becomes one three-operand instruction, as shifts already did. Output is otherwise the same, and there is no new API. (#48)

### Testing

* `tests/arm64interp` checks the arm64 printer against an interpreter of the amd64 program and one of the arm64 text, with and without stack-slot promotion, and fails on any difference. A self-test makes sure that it notices a changed instruction. It covers straight-line code only. (#50)
* Before this release, 100,000 random programs for `CALL` on arm64 and 200,000 for AVX-512 masks ran without a difference, and so did 132,000 random arm64 programs on real hardware, 36,000 of them on the final version of the arithmetic fold. (#48)
* The `packages` workflow shows the arithmetic fold changing the generated code of `minio/minlz`, `pierrec/lz4`, `klauspost/compress` (`zstd`, `huff0`, `s2`) and `dgryski/go-metro`, by removing register copies only. All other projects are unchanged. No benchmarks were run: a register copy is often free on modern cores, so the output is smaller but not necessarily faster. (#48)

## v0.7.2 (2026-12-19)

Requires Go 1.26 or later, and rejects `ARM64` text that reads flags it did not set. Other generated code does not change.

### Upgrading

* Go 1.26 or later is required, up from 1.25, as the current `golang.org/x` modules need it. (#41)
* `ARM64` text that reads condition flags which it did not set is now an error, so a build that used to pass may fail. Set the flags in the same text. (#37)

### Fixed

* An amd64 instruction between the setting and the reading of flags in `ARM64` text, such as `BSRQ`, may become arm64 ones that change the flags, and the result could be silently wrong. The documentation already ruled this out, but it was accepted. (#37)

### Testing

* The weekly stress workflow runs the random-program tests with new seeds each time, and CI runs on `main`. (#38)
* The third-party tests include generators that use `CALL`: the AES and P-256 generators of Go, `pierrec/lz4` and `minio/minlz`. (#36)
* The `packages` workflow shows how a pull request changes the assembly and stubs that avo generates for the third-party projects, compared with the latest release on `main`. (#40)
* Before this release, 100,000 random programs for AVX-512 masks, 142,000 for `CALL` on arm64, and 7,000 for arm64 instructions run on `main` without a difference.

## v0.7.1 (2026-12-13)

Fixes a regression in v0.7.0: some functions with a `CALL` failed with "failed to allocate registers". If that is the case for yours, add `NoRegisterArguments`. Other generated code does not change.

### Added

* `NoRegisterArguments` declares that the functions that a function calls take no arguments in registers, as is so for Go functions and `runtime·memmove`. Then avo can use all registers but BP up to the call. Without it, a register that was written for another purpose may be an argument, and v0.7.0 failed to allocate registers for some functions that v0.6.0 could. (#34)

### Changed

* If there are not enough registers, the error names those that are reserved because they may hold arguments of a `CALL`. Before, it only mentioned BP. (#34)

### Testing

* Random programs check that values survive in the registers that pass them to another function, on amd64 and arm64, and that AVX-512 masks and registers that were never written to are handled correctly. The inputs and outputs of AVX-512 instructions are checked against the CPU, if it has them. (#33)

## v0.7.0 (2026-12-13)

The first release of this soft fork. It adds arm64 output, and fixes bugs that could make generated amd64 code silently wrong or crash.

### Upgrading

* The module path is now `github.com/honeycombio/avo`. Change the imports of your generators and their `go.mod`; a `replace` directive does not work.
* Go 1.25 or later is required, up from 1.18.
* **Regenerate, and review the diff.** Output can change because of the changes and fixes below. The most likely change is a new `MOVL` from a register to itself, which clears the upper half of the register and was wrongly removed before. A few may be unnecessary, where avo cannot tell.
* **A generator that uses `CALL` may need changes.** These are now errors, as the generated code was wrong or could crash:
  * A virtual register that is needed after a `CALL`. Save it to memory from `AllocLocal`. (#19)
  * A `CALL` in a function with memory from `AllocLocal`, without `NoLocalPointers`. (#21)
  * A `CALL` of a function outside of the file while BP holds something else than the frame pointer. (#24)
* **`MOVD` with 32-bit memory moves 64 bits, as it does in Go.** avo listed it as a 32-bit move. Check your generators for it, and use `MOVL`, which now accepts vector registers. (#28)
* **Functions without AVX-512 instructions are limited to 16 vector registers.** If more are in use at once, allocation fails. Before, the function got `Y16` and up and crashed on CPUs without AVX-512. (#28)
* `MOVBQZX` from `AH`, `BH`, `CH` or `DH` is an error, like other instructions that cannot encode these registers. Go's assembler silently used another register. `MOVBLZX` does the same and works. (#29)
* A function with a `CALL` that sets many physical registers can run out of registers for virtual ones. It is enough to set one on a path that leads to the call, even if it is not an argument. (#30)
* If you generated arm64 output with an earlier commit of this soft fork, some instructions now take one or two more on arm64, as they handle all inputs like amd64: `BSFQ` and `BSRQ` with a source of zero, and `BZHIQ` and `BEXTRQ` with a count or start of 64 or more. In a hot loop that has no such inputs, you can write shorter ones with `Target` and `ARM64`. (#9, #25)
* Instructions with `.Z` and a memory destination, such as `VMOVDQU8_Z(Z0, K1, m)`, are no longer accepted. They do not exist, and crashed with an illegal instruction. (#23)
* `Doc` adds to the documentation of a function if it is called again, rather than replacing it. (#28)

### Added

* **arm64 output (experimental).** avo can lower a generator written for amd64 to Go arm64 assembly. With `-arch amd64,arm64 -out x.s` it writes `x_amd64.s` and `x_arm64.s`. An instruction that cannot be lowered stops generation with an error. Vector instructions are mostly limited to moves.
  * `CALL` of an ABI0 function is lowered too. (#4)
  * `-arm64-promote-stack-slots`, `-arm64-pair-vector-moves` and `-arm64-prefer-bmi2` enable optimizations that help on some CPUs only. Measure before you use them.
  * Functions whose names end in `_amd64` or `_bmi2` get `_arm64` instead. One `-stubs` file cannot declare both, so run the generator for each architecture if it has such functions. (#22)
  * `printer.NewARM64Asm` and `printer.NewARM64Stubs` provide the same as a library.
* **Code for one architecture.** `Target` returns the architecture being generated, for use in ordinary Go conditions. `ARM64` and `AMD64` add an instruction written as Go assembly, whose operands take part in register allocation. If `-arch` lists both architectures, `Target` runs the generator again for each. (#3, #14)
* `NoLocalPointers` declares that the memory from `AllocLocal` holds no pointers, like `NO_LOCAL_POINTERS` in Go assembly. Without it, the program crashed with "missing stackmap" if the stack grew or the garbage collector ran during a `CALL`. (#21)
* `InternalFunction` makes a function without a Go declaration, for use by other assembly in the same file. Thanks to Garrett Bodley. (#30)
* Tail calls. `JMP(LabelRef("·f(SB)"))` jumps to another function, which returns to the caller. avo prints it as `RET ·f(SB)`, which releases the frame first. (#30)
* `MOVL` to and from vector registers. (#28)
* `Component.Addr` and `MustAddr` return the address of a parameter or field of any type, such as an array. Other implementations of the `gotypes.Component` interface need these methods too. Thanks to Michael McLoughlin. (#30)
* `reg.VecRegisters` returns the first vector registers of a width. Thanks to BobDu. (#30)
* Gathers and scatters without a base register, as in `VPGATHERQQ Y1, (Y0*1), Y2`. Thanks to Vaughn Iverson. (#17)
* `PCALIGN`, with alignments from 8 to 2048. A label directly on a `PCALIGN` is an error, since Go's assembler mishandles jumps to it. Emit the `PCALIGN` before the label.

### Changed

* BP is not allocated to virtual registers in a function with a `CALL`. The execution tracer and the block and mutex profilers crashed if it was in use during one. A function that needs all 15 registers at once no longer generates. (#24)
* A virtual register is only in use once something may have been written to it. Before, the destination of a gather or a masked instruction took up a register from the start of the function, and functions with many of them failed with "failed to allocate registers". This can change which registers other code gets. Thanks to Dominik Honnef. (#16)
* `Package` loads the declarations for amd64 when the generator runs on another architecture, or for the architecture that `Target` returned. Functions declared in an `_amd64.go` file could not be implemented from an arm64 machine. Thanks to AmanBoronbaev. (#17)

### Fixed

* Virtual registers were taken to keep their values over a `CALL`, although the function called may overwrite any register. (#19)
* A virtual register could overwrite a physical register that held an argument of a later `CALL`. (#30)
* `Store` of a vector register to a 32-bit integer, such as a `uint32` result, also overwrote the 4 bytes after it. `Load` read 4 bytes too many. (#28)
* `PHSUBW`, `PHSUBSW` and `PHSUBD` with the same register as both sources were treated as reading nothing, so it could be overwritten before them. (#29)
* `CRC32B` from the low byte of `SI`, `DI` or `BP` read `DH`, `BH` or `CH`. (#29)
* A virtual register used with `As8H` could be allocated to one that has no high byte, and generation failed with "non physical register found". (#29)
* A run that failed left empty output files, which could make the next run fail too. (#28)
* Line breaks in `Doc` and `Comment` produced invalid output. (#28)
* Instructions with a VEX or EVEX prefix were not known to clear the rest of a vector register that they write. Another value in its upper half could be lost. (#20)
* `-stubs -` without `-out` failed, as the assembly had closed stdout. (#22)
* Parameters, results and fields of a named type, such as `type ID uint64`, could not be loaded or stored. Thanks to greatroar. (#17)
* `MOVL` from a register to itself, and `MOVQ` from a vector register to itself, were removed, although they clear the rest of the register. The register allocator can create such a move from one between two virtual registers. They are now removed only if that makes no difference. (#7, #13, #29)
* Masked instructions whose sources are the same register, such as `VPSUBB X1, X1, K1, X2`, were treated as reading nothing. The mask, or the destination when merging, could be overwritten before them. (#7)
* `AESDEC`, `AESDECLAST` and `PSIGNB`/`W`/`D` were not known to read their destination, nor `CMPXCHGB`/`W`/`L`/`Q` to use the accumulator. Those registers could be overwritten before them. (#7)
* `XCHGL` of a virtual register with itself did not clear the upper half of the register if that was `AX`. (#31)
* Of two moves from a register to itself in a row, only the first was removed. (#13)
* A jump to the next label is also removed if there is a comment or a `PCALIGN` between.

### Testing

* The arm64 lowering is tested by running the same functions on both architectures, including random programs. `klauspost/compress` is generated and tested on arm64 in CI.
* The inputs and outputs of about 2,540 amd64 instruction forms are checked against the CPU.
* Random programs with virtual registers are compared on the CPU with the same programs using fixed ones. (#32)
