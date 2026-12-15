//go:build !js

package main

import "runtime/metrics"

func unreturnedHeapBytes() uint64 {
	s := [1]metrics.Sample{{Name: "/memory/classes/heap/free:bytes"}}
	metrics.Read(s[:])
	if s[0].Value.Kind() == metrics.KindUint64 {
		return s[0].Value.Uint64()
	}
	return 0
}
