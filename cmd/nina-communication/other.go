//go:build !wasip1

// nina-communication is a WASM module: built for wasip1 (see main.go), Nina loads it.
package main

func main() {
	println("nina-communication: a WASM module for Nina (GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared, or TinyGo)")
}
