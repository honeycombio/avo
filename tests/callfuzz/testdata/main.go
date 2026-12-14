// Command main runs programs and prints the first wrong value that each leaves.
package main

import "fmt"

// state is what programs store to: the values that were passed, and a word for others.
type state [8]uint64

type program struct {
	seed int64
	run  func(*state)
	want state
}

func main() {
	for _, p := range programs {
		var got state
		p.run(&got)
		got[len(got)-1] = 0
		for i := range got {
			if got[i] != p.want[i] {
				fmt.Printf("%d register %d: got %d, want %d\n", p.seed, i, got[i], p.want[i])
				break
			}
		}
	}
	fmt.Println("done")
}
