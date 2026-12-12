package health

import (
	"context"
	"io"
	"net/http"
	"testing"
	"time"
)

func TestHealthServesOK(t *testing.T) {
	probe, err := New("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- probe.Run(ctx) }()

	response, err := http.Get("http://" + probe.listener.Addr().String() + "/health")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("статус: %d", response.StatusCode)
	}
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "ok" {
		t.Fatalf("тело: %q", body)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("сервер не остановился")
	}
}

func TestNewRejectsBusyAddress(t *testing.T) {
	probe, err := New("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_ = probe.Run(ctx)
	}()
	if _, err := New(probe.listener.Addr().String()); err == nil {
		t.Fatal("занятый адрес принят")
	}
}
