package maskfuzz

import (
	"errors"
	"flag"
	"fmt"
	"math/rand/v2"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/honeycombio/avo/ir"
	"github.com/honeycombio/avo/operand"
	"github.com/honeycombio/avo/pass"
	"github.com/honeycombio/avo/printer"
	"github.com/honeycombio/avo/reg"
)

var (
	seed        = flag.Uint64("seed", 1, "seed of the first program")
	numPrograms = flag.Int("programs", 2000, "number of programs")
)

// TestPrograms checks that random programs do the same before and after compilation.
// To run others:
//
//	go test ./tests/maskfuzz -programs 100000 -seed 5000
func TestPrograms(t *testing.T) {
	results := make([]result, *numPrograms)
	var wg sync.WaitGroup
	limit := make(chan struct{}, runtime.GOMAXPROCS(0))
	for i := range results {
		wg.Go(func() {
			limit <- struct{}{}
			defer func() { <-limit }()
			results[i] = check(*seed+uint64(i), nil)
		})
	}
	wg.Wait()

	var total result
	failed := 0
	for i, r := range results {
		total.unallocated += r.unallocated
		total.compared += r.compared
		if r.err == nil {
			continue
		}
		s := *seed + uint64(i)
		if failed++; failed > 3 {
			t.Errorf("seed %d fails too: %v", s, r.err)
			continue
		}
		t.Errorf("seed %d: %v\n%s", s, r.err, minimize(s))
	}
	t.Logf("compared %d bytes; %d programs of %d need too many registers", total.compared, total.unallocated, len(results))
	if total.unallocated > len(results)/4 || total.compared < 500*len(results) {
		t.Errorf("the programs test too little")
	}
}

// result is that of a program, or of many.
type result struct {
	err         error
	unallocated int // needs more registers than there are
	compared    int // bytes of memory, for all inputs
}

// check compares what a program does before and after compilation, without the nodes
// that are in drop.
func check(seed uint64, drop map[int]bool) (r result) {
	defer func() {
		if p := recover(); p != nil {
			r.err = fmt.Errorf("%v", p)
		}
	}()
	c, err := compile(seed, drop)
	if err != nil {
		if strings.Contains(err.Error(), "failed to allocate registers") {
			return result{unallocated: 1}
		}
		return result{err: err}
	}
	for input := range uint64(6) {
		n, err := c.compare(seed + input<<32)
		r.compared += n
		if err != nil {
			r.err = fmt.Errorf("input %d: %w", input, err)
			break
		}
	}
	return r
}

// compilation is a program before and after compilation.
type compilation struct {
	original, compiled *ir.Function

	// instructions is those of the compiled program, by the node of the original they
	// were. Some were removed.
	instructions map[int]*ir.Instruction
}

func compile(seed uint64, drop map[int]bool) (*compilation, error) {
	var files [2]*ir.File
	for i := range files {
		f, err := newProgram(seed)
		if err != nil {
			return nil, err
		}
		fn := f.Functions()[0]
		var nodes []ir.Node
		for i, n := range fn.Nodes {
			if !drop[i] {
				nodes = append(nodes, n)
			}
		}
		fn.Nodes = nodes
		files[i] = f
	}
	c := &compilation{files[0].Functions()[0], files[1].Functions()[0], map[int]*ir.Instruction{}}
	nodes := slices.Clone(c.compiled.Nodes)
	if err := pass.Compile.Execute(files[1]); err != nil {
		return nil, err
	}
	kept := map[*ir.Instruction]bool{}
	for _, i := range c.compiled.Instructions() {
		kept[i] = true
	}
	for n := range nodes {
		if i, ok := nodes[n].(*ir.Instruction); ok && kept[i] {
			c.instructions[n] = i
		}
	}
	return c, nil
}

// compare runs both programs side by side, and returns how many bytes of memory they
// wrote. Where the original reads a register that nothing has written to, it gets what
// is in the register that the compiled program uses for it. Then both have to do
// exactly the same, even if their results are of no use.
func (c *compilation) compare(seed uint64) (int, error) {
	random := rand.New(rand.NewPCG(seed, 1))
	compiled, original := newMachine(seed), newMachine(seed)
	compiled.undefined = func(id reg.ID) *value {
		v := randomValue(random)
		compiled.registers[id] = v
		return v
	}
	original.undefined = func(id reg.ID) *value {
		if id.IsVirtual() {
			id = c.compiled.Allocation[id]
		}
		return compiled.register(id)
	}

	labels := map[operand.LabelRef]int{}
	for i, n := range c.original.Nodes {
		if l, ok := n.(ir.Label); ok {
			labels[operand.LabelRef(l)] = i
		}
	}
	for node, steps := 0, 0; ; node, steps = node+1, steps+1 {
		if steps > 10000 { // can only happen to what is left of a program
			return 0, nil
		}
		i, ok := c.original.Nodes[node].(*ir.Instruction)
		if !ok {
			continue
		}
		if i.Opcode == "RET" {
			break
		}
		// The original comes first, as the other may overwrite what it reads.
		taken := original.execute(i)
		if j := c.instructions[node]; j != nil && compiled.execute(j) != taken {
			return 0, fmt.Errorf("takes another branch at %s", i.Opcode)
		}
		if taken {
			node = labels[i.Operands[0].(operand.LabelRef)]
		}
	}
	for a, want := range original.memory {
		if got, ok := compiled.memory[a]; !ok || got != want {
			return 0, fmt.Errorf("byte %d of the state is %#x, want %#x", a-stateAddress, got, want)
		}
	}
	if len(compiled.memory) != len(original.memory) {
		return 0, errors.New("writes other memory")
	}
	return len(original.memory), nil
}

// randomValue returns what may be in a register at first.
func randomValue(r *rand.Rand) *value {
	v := new(value)
	kind := r.IntN(6)
	for i := range 8 {
		switch kind {
		case 0: // zero
		case 1:
			v.setWord(i, 1<<64-1)
		case 2:
			v.setWord(i, r.Uint64N(64))
		default:
			v.setWord(i, r.Uint64())
		}
	}
	return v
}

// minimize removes instructions from a program that fails for as long as it does, and
// returns the assembly before and after compilation.
func minimize(seed uint64) string {
	f, err := newProgram(seed)
	if err != nil {
		return err.Error()
	}
	drop := map[int]bool{}
	for again := true; again; {
		again = false
		for i, n := range f.Functions()[0].Nodes {
			if inst, ok := n.(*ir.Instruction); !ok || inst.IsTerminal || drop[i] {
				continue
			}
			drop[i] = true
			if _, err := compile(seed, drop); err == nil && check(seed, drop).err != nil {
				again = true
			} else { // works, or is not a program
				delete(drop, i)
			}
		}
	}
	c, err := compile(seed, drop)
	if err != nil {
		return err.Error()
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%v, after removing other instructions:\n", check(seed, drop).err)
	for _, n := range c.original.Nodes {
		switch n := n.(type) {
		case ir.Label:
			fmt.Fprintf(&b, "%s:\n", n)
		case *ir.Instruction:
			var operands []string
			for _, o := range n.Operands {
				operands = append(operands, o.Asm())
			}
			fmt.Fprintf(&b, "\t%s %s\n", n.OpcodeWithSuffixes(), strings.Join(operands, ", "))
		}
	}
	out := ir.NewFile()
	out.AddSection(c.compiled)
	asm, err := printer.NewGoAsm(printer.Config{Name: "maskfuzz"}).Print(out)
	if err != nil {
		return err.Error()
	}
	return b.String() + string(asm)
}
