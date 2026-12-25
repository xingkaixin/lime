package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCachedAvatarWhileFetching(t *testing.T) {
	const email = "author@example.test"
	dir := t.TempDir()
	cache := filepath.Join(dir, "avatars")
	if err := os.Mkdir(cache, 0o755); err != nil {
		t.Fatal(err)
	}
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(cache, fmt.Sprintf("%x", sha256.Sum256([]byte(email))))
	if err := os.WriteFile(path, data.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	for range cap(avatarFetchSlots) {
		avatarFetchSlots <- struct{}{}
		defer func() { <-avatarFetchSlots }()
	}
	loaded := make(chan bool, 1)
	go func() { loaded <- loadAvatar(dir, email) != nil }()
	select {
	case ok := <-loaded:
		if !ok {
			t.Fatal("cached avatar did not decode")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cached avatar waited for a download slot")
	}
}
