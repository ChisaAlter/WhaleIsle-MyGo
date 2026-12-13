//go:build !windows

package main

func run(_ []string) int {
	return 0
}

func main() {
	_ = run(nil)
}
