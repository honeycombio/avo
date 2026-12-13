// Package allocfuzz tests register allocation with random programs. It compiles
// each twice: with virtual registers, as generators normally use them, and with a
// physical register of its own for every one of them, which needs none of avo's
// passes. Then it runs both and compares what they leave in memory.
//
// This finds mistakes in what avo takes instructions to read and write, in how it
// allocates registers, and in what it removes afterwards. All of them otherwise
// tend to show only as a wrong result, in the rare program that is affected.
package allocfuzz
