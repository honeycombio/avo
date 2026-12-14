// Package callfuzz tests with random programs that values survive in the registers
// that pass them to another function. Assembly functions can take arguments and return
// results in registers of their choice, which avo cannot tell from the call. It must
// not give these registers to virtual ones that are in use in the meantime.
package callfuzz
