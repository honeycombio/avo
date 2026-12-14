// Package maskfuzz tests register allocation with random programs that use AVX-512
// masks, and registers that nothing has written to. It runs each with an interpreter,
// before and after compilation at the same time, and compares what they leave in
// memory. So it needs no particular CPU.
//
// What is in a register that nothing has written to is undefined, but the result may
// still depend on it, as with instructions that keep some of their destination. The
// interpreter gives the program before compilation what the other has there, so that
// the results have to be the same regardless.
//
// See package allocfuzz for programs of most other instructions, which run on the CPU.
package maskfuzz
