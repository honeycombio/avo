// Command target generates a function that differs by architecture.
package main

import (
	"flag"
	"os"

	. "github.com/honeycombio/avo/build"
	. "github.com/honeycombio/avo/operand"
)

var (
	differ = flag.Bool("differ", false, "generate another function for arm64")
	stub   = flag.Bool("stub", false, "implement a function declared for each architecture only")
	fail   = flag.String("fail", "", "architecture to fail for")
)

func main() {
	arch := Target()
	if arch == *fail {
		os.Exit(3)
	}

	TEXT("F", 0, "func(x, y uint64) uint64")
	x := Load(Param("x"), GP64())
	y := Load(Param("y"), GP64())
	if arch == "arm64" {
		ARM64("MADD %0, %1, %0, %1", []Op{x, y}, []Op{y})
	} else {
		AMD64("ADDQ %0, %1", []Op{x, y}, []Op{y})
	}
	Store(y, ReturnIndex(0))
	RET()

	if *stub {
		Package("./testdata/arch")
		Implement(map[string]string{"amd64": "Add", "arm64": "Sub"}[arch])
		RET()
	}

	if *differ && arch == "arm64" {
		TEXT("G", 0, "func()")
		RET()
	}
	Generate()
}
