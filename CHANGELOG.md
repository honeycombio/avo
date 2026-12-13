# Changelog

Releases up to v0.6.0 are those of [`mmcloughlin/avo`](https://github.com/mmcloughlin/avo/releases).

## v0.7.0 (2026-12-13)

The first release of this fork. It adds arm64 output, and fixes three bugs that could make generated amd64 code silently wrong.

### Upgrading

* The module path is now `github.com/honeycombio/avo`. Change the imports of your generators and their `go.mod`; a `replace` directive does not work.
* Go 1.25 or later is required, up from 1.18.
* **Regenerate, and review the diff.** Output can change because of the changes and fixes below. The most likely change is a new `MOVL` from a register to itself, which clears the upper half of the register and was wrongly removed before. A few may be unnecessary, where avo cannot tell.

### Added

* **arm64 output (experimental).** avo can lower a generator written for amd64 to Go arm64 assembly. With `-arch amd64,arm64 -out x.s` it writes `x_amd64.s` and `x_arm64.s`. An instruction that cannot be lowered stops generation with an error. Vector instructions are mostly limited to moves.
  * `CALL` of an ABI0 function is lowered too. (#4)
  * `-arm64-promote-stack-slots`, `-arm64-pair-vector-moves` and `-arm64-prefer-bmi2` enable optimizations that help on some CPUs only. Measure before you use them.
  * `printer.NewARM64Asm` provides the same as a library.
* **Code for one architecture.** `Target` returns the architecture being generated, for use in ordinary Go conditions. `ARM64` and `AMD64` add an instruction written as Go assembly, whose operands take part in register allocation. If `-arch` lists both architectures, `Target` runs the generator again for each. (#3, #14)
* Gathers and scatters without a base register, as in `VPGATHERQQ Y1, (Y0*1), Y2`. Thanks to Vaughn Iverson. (#17)
* `PCALIGN`, with alignments from 8 to 2048. A label directly on a `PCALIGN` is an error, since Go's assembler mishandles jumps to it. Emit the `PCALIGN` before the label.

### Changed

* A virtual register is only in use once something may have been written to it. Before, the destination of a gather or a masked instruction took up a register from the start of the function, and functions with many of them failed with "failed to allocate registers". This can change which registers other code gets. Thanks to Dominik Honnef. (#16)
* `Package` loads the declarations for amd64 when the generator runs on another architecture, or for the architecture that `Target` returned. Functions declared in an `_amd64.go` file could not be implemented from an arm64 machine. Thanks to AmanBoronbaev. (#17)

### Fixed

* Parameters, results and fields of a named type, such as `type ID uint64`, could not be loaded or stored. Thanks to greatroar. (#17)
* `MOVL` from a register to itself, and `MOVQ` from a vector register to itself, were removed, although they clear the rest of the register. The register allocator can create such a move from one between two virtual registers. They are now removed only if that makes no difference. (#7, #13)
* Masked instructions whose sources are the same register, such as `VPSUBB X1, X1, K1, X2`, were treated as reading nothing. The mask, or the destination when merging, could be overwritten before them. (#7)
* `AESDEC`, `AESDECLAST` and `PSIGNB`/`W`/`D` were not known to read their destination, nor `CMPXCHGB`/`W`/`L`/`Q` to use the accumulator. Those registers could be overwritten before them. (#7)
* Of two moves from a register to itself in a row, only the first was removed. (#13)
* A jump to the next label is also removed if there is a comment or a `PCALIGN` between.

### Testing

* The arm64 lowering is tested by running the same functions on both architectures, including random programs. `klauspost/compress` is generated and tested on arm64 in CI.
* The inputs and outputs of about 2,540 amd64 instruction forms are checked against the CPU.
