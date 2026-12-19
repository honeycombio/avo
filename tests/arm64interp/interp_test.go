package arm64interp

import (
	"flag"
	"fmt"
	"math/rand"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/honeycombio/avo/ir"
	"github.com/honeycombio/avo/pass"
	"github.com/honeycombio/avo/printer"
)

var (
	seed     = flag.Int64("interp-seed", 1, "seed of the first program")
	programs = flag.Int("interp-programs", 3000, "number of programs; each is run with and without stack-slot promotion")
	show     = flag.Bool("interp-show", false, "print every program with its arm64 text")
)

// outcome is what comparing one program found.
type outcome int

const (
	agreed   outcome = iota // the two machines left the same state
	refused                 // the printer rejected the program, which is not a failure
	mismatch                // the machines differ
	crashed                 // something other than a refusal panicked
)

// startState returns the two machines with the same starting registers, and
// the register families in order.
func startState(seed int64) (*x86Machine, *arm64Machine, []int) {
	values := rand.New(rand.NewSource(seed ^ 0x5eed))
	x := &x86Machine{slots: map[int]uint64{}}
	a := &arm64Machine{r: map[string]uint64{}, mem: map[string]uint64{}}
	families := make([]int, 0, len(armRegs))
	for fam := range armRegs {
		families = append(families, fam)
	}
	sort.Ints(families)
	for _, fam := range families {
		var v uint64
		switch values.Intn(4) {
		case 0:
			v = uint64(values.Intn(8))
		case 1:
			v = ^uint64(values.Intn(8))
		default:
			v = values.Uint64()
		}
		x.r[fam] = v
		a.r[armRegs[fam]] = v
	}
	return x, a, families
}

// runX86 runs the instructions of fn on x, and returns them as text.
func runX86(x *x86Machine, fn *ir.Function) []string {
	var listing []string
	for _, n := range fn.Nodes {
		if i, ok := n.(*ir.Instruction); ok {
			ops := make([]string, len(i.Operands))
			for k, o := range i.Operands {
				ops[k] = o.Asm()
			}
			listing = append(listing, i.Opcode+" "+strings.Join(ops, ", "))
			x.step(i)
		}
	}
	return listing
}

// runARM64 runs the instructions of a printed function, from its TEXT line, on a.
func runARM64(a *arm64Machine, body string) {
	for _, l := range strings.Split(body, "\n")[1:] {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "//") {
			a.step(l)
		}
	}
}

// compare generates the program of a seed, runs it as x86 and as the arm64 text
// that the printer makes of it, and compares the state. If tamper is not nil, it
// changes the arm64 text first, to check that a difference is found.
func compare(seed int64, promote bool, tamper func(string) string) (result outcome, detail string) {
	defer func() {
		if r := recover(); r != nil {
			s := fmt.Sprint(r)
			if strings.HasPrefix(s, "arm64:") {
				result, detail = refused, s
				return
			}
			result, detail = crashed, s
		}
	}()
	f, err := program(seed).Result()
	if err != nil {
		return refused, err.Error()
	}
	for _, fn := range f.Functions() {
		fn.NoLocalPointers = true
	}
	if err := pass.Compile.Execute(f); err != nil {
		return refused, err.Error()
	}
	out, err := printer.NewARM64Asm(printer.Config{ARM64PromoteStackSlots: promote}).Print(f)
	if err != nil {
		return refused, err.Error()
	}

	x, a, families := startState(seed)
	listing := runX86(x, f.Functions()[0])
	text := string(out)
	i := strings.Index(text, "TEXT")
	if i < 0 {
		return crashed, "no TEXT in the printed function"
	}
	body := text[i:]
	if tamper != nil {
		body = tamper(body)
	}
	runARM64(a, body)

	// With promotion, a register may hold a slot's value, so only the digest in
	// R15 is the same. That register is live on entry, so no pass can drop it.
	var diffs []string
	for _, fam := range families {
		if promote && fam != 15 {
			continue
		}
		if got, want := a.r[armRegs[fam]], x.r[fam]; got != want {
			diffs = append(diffs, fmt.Sprintf("family %d (%s): x86 %#x arm64 %#x", fam, armRegs[fam], want, got))
		}
	}
	detail = fmt.Sprintf("--- x86:\n%s\n--- arm64:\n%s", strings.Join(listing, "\n"), body)
	if len(diffs) > 0 {
		return mismatch, strings.Join(diffs, "; ") + "\n" + detail
	}
	if *show {
		return agreed, detail
	}
	return agreed, ""
}

// TestPrograms checks that the printer's arm64 does what the amd64 does.
func TestPrograms(t *testing.T) {
	var counts [4]int
	failures := 0
	for s := *seed; s < *seed+int64(*programs); s++ {
		for _, promote := range []bool{false, true} {
			result, detail := compare(s, promote, nil)
			counts[result]++
			switch {
			case result == mismatch || result == crashed:
				t.Errorf("seed %d, promote %v: %v: %s", s, promote, [...]string{"", "", "differs", "crashed"}[result], detail)
				if failures++; failures >= 5 {
					t.Fatal("stopping after 5 failures")
				}
			case *show:
				t.Logf("seed %d, promote %v:\n%s", s, promote, detail)
			}
		}
	}
	t.Logf("%d agreed, %d refused by the printer", counts[agreed], counts[refused])
	// A printer that refused everything would pass.
	if total := counts[agreed] + counts[refused]; counts[agreed] < total/2 {
		t.Errorf("only %d of %d runs were compared; the generator makes too many programs that the printer refuses", counts[agreed], total)
	}
}

// replaceLast replaces the last match of re in s, or returns s if none.
func replaceLast(s string, re *regexp.Regexp, repl func(match string) string) string {
	all := re.FindAllStringIndex(s, -1)
	if len(all) == 0 {
		return s
	}
	m := all[len(all)-1]
	return s[:m[0]] + repl(s[m[0]:m[1]]) + s[m[1]:]
}

// TestDetectsDifference checks that a change to the arm64 text is found, which
// is what would happen if the printer made one. The changes are to the last
// instructions, which fold the state into R15, so they cannot be dead code.
func TestDetectsDifference(t *testing.T) {
	eor := regexp.MustCompile(`EOR\s+R\d+,`)
	ror := regexp.MustCompile(`(?m)^\s*ROR\s.*\n`)
	for _, c := range []struct {
		name   string
		tamper func(string) string
	}{
		{"operation", func(s string) string {
			return replaceLast(s, eor, func(m string) string { return strings.Replace(m, "EOR", "ORR", 1) })
		}},
		{"register", func(s string) string {
			return replaceLast(s, eor, func(m string) string {
				if strings.Contains(m, "R0,") {
					return "EOR R1,"
				}
				return "EOR R0,"
			})
		}},
		{"dropped", func(s string) string { return replaceLast(s, ror, func(string) string { return "" }) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			const programs = 200
			found, tried := 0, 0
			for s := int64(1); s <= programs; s++ {
				if result, _ := compare(s, false, nil); result != agreed {
					continue
				}
				tried++
				if result, _ := compare(s, false, c.tamper); result == mismatch || result == crashed {
					found++
				}
			}
			// A change can be invisible: it does nothing when the state it
			// reads is zero, which the generator makes often on purpose.
			if tried < programs/2 || found < tried*7/10 {
				t.Errorf("found %d of %d changes in %d programs", found, tried, programs)
			}
		})
	}
}
