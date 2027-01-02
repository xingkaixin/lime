//go:build !js

package main

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/egoist/mygo/netproxy"
)

var (
	// avatarClient may be overridden by tests; nil uses defaultAvatarClient.
	avatarClient        *http.Client
	defaultAvatarClient = sync.OnceValue(func() *http.Client {
		tr := netproxy.Transport().Clone()
		tr.DialContext = (&net.Dialer{
			Timeout:   5 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext
		tr.TLSHandshakeTimeout = 5 * time.Second
		tr.ResponseHeaderTimeout = 8 * time.Second
		tr.MaxIdleConnsPerHost = 4
		return &http.Client{
			Transport: tr,
			Timeout:   10 * time.Second,
		}
	})
)

func getAvatarClient() *http.Client {
	if avatarClient != nil {
		return avatarClient
	}
	return defaultAvatarClient()
}

func fetchAvatar(email string) ([]byte, error) {
	u := avatarURL(email)
	if u == "" {
		return []byte{}, nil
	}
	resp, err := getAvatarClient().Get(u)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		// Drain short error bodies so keep-alive connections can be reused.
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return []byte{}, nil
	case resp.StatusCode != http.StatusOK:
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("%s: %s", u, resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 1<<20))
}
