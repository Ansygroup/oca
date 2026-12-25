// SPDX-License-Identifier: Apache-2.0

package relay

import (
	"context"
	"io"
	"testing"
	"time"
)

func TestChannelCloseDoesNotBlockOtherFrames(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	session := &RelaySession{Cancel: cancel, Done: make(chan struct{})}
	sessions := map[string]*RelaySession{"slow": session}
	w := &FrameWriter{Writer: io.Discard}
	done := make(chan error, 1)
	ready := false
	go func() {
		err := HandleRelayFrame(t.Context(), nil, "", nil, sessions, w, value{"op": "close", "channel": "slow"}, nil)
		if err == nil {
			err = HandleRelayFrame(t.Context(), nil, "", nil, sessions, w, value{"op": "ready", "version": Version}, func() error { ready = true; return nil })
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil || !ready || ctx.Err() == nil {
			t.Fatalf("error=%v ready=%v cancelled=%v", err, ready, ctx.Err())
		}
	case <-time.After(time.Second):
		close(session.Done)
		<-done
		t.Fatal("channel cleanup blocked subsequent frames")
	}
	if len(sessions) != 1 {
		t.Fatal("unfinished cleanup must remain tracked")
	}
	close(session.Done)
	reapClosedSessions(sessions)
	if len(sessions) != 0 {
		t.Fatal("finished cleanup was not reaped")
	}
}
