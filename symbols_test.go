package main

import (
	"strings"
	"testing"
)

func TestCallGraph(t *testing.T) {
	main := parseGoSource("main.go", `package main
import lib "sample/shell/fib"
func main(){ execInput() }
func execInput(){
  // lib.Fib()
  println("mess()")
  lib.Fib()
  mess(); mess()
}
func mess(){ mess() }
func shadow(){
  mess:=func(){}
  mess()
}
`)
	fib := parseGoSource("fib/fib.go", `package fib
//line wrong.go:1100
func Fib(){ Cal() }
func Cal(){}
`)
	rev := strings.Repeat("b", 40)
	index := buildSymbols([]*goSource{main, fib}, "/repos/a/shell", rev, "", false)
	f := index.Functions
	if len(f) != 6 || len(f[0].Calls) != 1 || f[0].Calls[0].To != 1 || len(f[1].Calls) != 3 || len(f[2].Calls) != 1 || f[2].Calls[0].To != 2 || len(f[3].Calls) != 0 {
		t.Fatalf("direct calls %+v", f)
	}
	if a := f[1].Calls; a[0].To != 4 || !a[0].Candidate || a[0].Line != 7 || a[0].Column != 7 || a[1].Column == a[2].Column {
		t.Fatalf("lost or misplaced call site %+v", a)
	}
	if f[4].Start != 3 || f[4].Calls[0].To != 5 || !strings.HasSuffix(f[4].URL, rev+"#L3") || f[4].Preview[0] != "func Fib(){ Cal() }" {
		t.Fatalf("preview is not pinned to the target %+v", f[4])
	}
	withModule := buildSymbols([]*goSource{fib, main}, "/repos/a/shell", rev, "sample/shell", false)
	if site := withModule.Functions[3].Calls[0]; site.Candidate || site.To != 0 {
		t.Fatalf("reverse view %+v", site)
	}
	unrelated := buildSymbols([]*goSource{main, fib}, "", rev, "other/module", false)
	if len(unrelated.Functions[1].Calls) != 2 {
		t.Fatal("matched an external import by basename")
	}
	duplicate := parseGoSource("fib/variant.go", "package fib\nfunc Fib(){}")
	ambiguous := buildSymbols([]*goSource{main, fib, duplicate}, "", rev, "sample/shell", false)
	if len(ambiguous.Targets) > 0 || len(ambiguous.Functions[1].Calls) != 2 {
		t.Fatal("chose an ambiguous definition")
	}
}

func TestCallGraphBounds(t *testing.T) {
	code := "package main\nfunc first(){\n" + strings.Repeat("first()\n", 540) + "}\n"
	src := parseGoSource("demo.go", code)
	idx := buildSymbols([]*goSource{src}, "", "", "", false)
	if !idx.Partial || len(idx.Functions[0].Calls) != 512 || len(idx.Functions[0].Preview) > 12 {
		t.Fatal("call graph exceeded limits")
	}
}
