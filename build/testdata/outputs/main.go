// Command outputs generates a function of a given name.
package main

import (
	"flag"

	. "github.com/honeycombio/avo/build"
)

var (
	name   = flag.String("name", "F", "name of the function")
	target = flag.Bool("target", false, "call Target")
)

func main() {
	flag.Parse()
	if *target {
		Target()
	}
	TEXT(*name, 0, "func(x, y uint64) uint64")
	x := Load(Param("x"), GP64())
	y := Load(Param("y"), GP64())
	ADDQ(x, y)
	Store(y, ReturnIndex(0))
	RET()
	Generate()
}
