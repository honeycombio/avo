// Package issue479 tests that registers are only live once something has been
// written to them. The destination of a gather is also an input, as its elements
// are kept where the mask is not set, so it used to take up a register from the
// start of the function.
package issue479
