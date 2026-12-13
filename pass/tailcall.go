package pass

import (
	"fmt"

	"github.com/honeycombio/avo/ir"
)

// TailCalls replaces each JMP to another function, as in JMP ·f(SB), with a RET to
// it. This also jumps there, but first releases the frame, as the other function
// returns to the caller of this one. avo may add a frame later, so it does not
// depend on whether there is one now.
func TailCalls(fn *ir.Function) error {
	for _, i := range fn.Instructions() {
		target := i.SymbolTarget()
		switch {
		case !i.IsBranch || target == "":
		case i.IsConditional:
			return fmt.Errorf("function %s: %s %s: a conditional jump cannot leave the function; use it to jump over a JMP", fn.Name, i.Opcode, target)
		default:
			i.Opcode = "RET"
			i.IsBranch = false
			i.IsTerminal = true
		}
	}
	return nil
}
