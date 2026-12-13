package build

import (
	"strings"
	"testing"
)

func TestInternalFunctionErrors(t *testing.T) {
	cases := []struct {
		Name  string
		Build func(*Context)
		Error string // or nothing, if it is allowed
	}{
		{"Doc", func(c *Context) { c.Doc("f does something.") }, ""},
		{"Signature", func(c *Context) { c.SignatureExpr("func(x uint64)") }, "internal function f cannot have a signature"},
		{"Pragma", func(c *Context) { c.Pragma("noescape") }, "internal function f has no declaration for the pragma noescape"},
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			ctx := NewContext()
			ctx.InternalFunction("f")
			c.Build(ctx)
			ctx.RET()
			_, err := ctx.Result()
			if (err != nil) != (c.Error != "") || err != nil && !strings.Contains(err.Error(), c.Error) {
				t.Errorf("got error %v; expect %q", err, c.Error)
			}
		})
	}
}
