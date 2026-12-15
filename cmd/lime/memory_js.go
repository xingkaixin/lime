//go:build js

package main

// WebAssembly linear memory cannot be returned to the OS, so avoid pulling in
// runtime/metrics solely to trigger debug.FreeOSMemory.
func unreturnedHeapBytes() uint64 { return 0 }
