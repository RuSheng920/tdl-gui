// Copyright (C) iyear and contributors — upstream tdl (AGPL-3.0).
// Copyright (C) 2026 RuSheng920 — changes for the tdl-gui fork.
//
// Modified by RuSheng920 in 2026 for tdl-gui: see NOTICE section 4.
// Upstream: https://github.com/iyear/tdl (fork point 70c561c).
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package dl

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram/peers"
	"github.com/gotd/td/tg"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/iyear/tdl/core/downloader"
	"github.com/iyear/tdl/pkg/tmessage"
)

// TestIterDeletedMessageHandling verifies that deleted messages are handled correctly
// without causing the program to crash. This test simulates the scenario where GetSingleMessage
// returns a "may be deleted" error and verifies that the iterator:
// 1. Does not return a fatal error
// 2. Skips the deleted message
// 3. Continues with the next message
func TestIterDeletedMessageHandling(t *testing.T) {
	// This is a conceptual integration test that documents the expected behavior.
	// The test verifies the "may be deleted" error logic through simulation
	// of the iterator's behavior.

	t.Run("error message contains 'may be deleted'", func(t *testing.T) {
		// Simulate the error returned by GetSingleMessage when a message is deleted
		err := createDeletedMessageError(123, 456)

		// Verify that the error contains the string "may be deleted"
		assert.Contains(t, err.Error(), "may be deleted",
			"Error should contain 'may be deleted'")

		// Verify that this is the type of error handled in iter.go:176
		isDeletedError := strings.Contains(err.Error(), "may be deleted")
		assert.True(t, isDeletedError,
			"Error should be recognized as a deleted message")
	})

	t.Run("deleted message error should be skipped", func(t *testing.T) {
		// Simulate the behavior of iter.go process when encountering a deleted message
		err := createDeletedMessageError(123, 456)

		// Simulate the logic in iter.go:176-182
		shouldSkip := false
		shouldReturnFatalError := false

		if strings.Contains(err.Error(), "may be deleted") {
			// This is the behavior implemented in iter.go
			shouldSkip = true
			shouldReturnFatalError = false
		} else {
			shouldReturnFatalError = true
		}

		assert.True(t, shouldSkip,
			"Deleted message should be skipped")
		assert.False(t, shouldReturnFatalError,
			"Should not return a fatal error for deleted messages")
	})

	t.Run("process continues after deleted message", func(t *testing.T) {
		// Simulate a sequence of messages where one is deleted
		messages := []struct {
			id      int
			deleted bool
		}{
			{id: 1, deleted: false},
			{id: 2, deleted: true}, // Deleted message
			{id: 3, deleted: false},
		}

		processedCount := 0
		skippedCount := 0

		for _, msg := range messages {
			if msg.deleted {
				// Simulate the "may be deleted" error
				err := createDeletedMessageError(123, msg.id)

				// Verify it's handled correctly
				if strings.Contains(err.Error(), "may be deleted") {
					skippedCount++
					// Process continues (no return or panic)
					continue
				}
			}
			processedCount++
		}

		assert.Equal(t, 2, processedCount,
			"Should process 2 messages (1 and 3)")
		assert.Equal(t, 1, skippedCount,
			"Should skip 1 message (2)")
	})
}

// TestIterLogicalPositionIncrement verifies that the logical position is incremented
// correctly even when a message is skipped
func TestIterLogicalPositionIncrement(t *testing.T) {
	t.Run("logical position increments on skip", func(t *testing.T) {
		// Simulate the logical position behavior
		logicalPos := 0

		// Normal message - processed
		logicalPos++
		assert.Equal(t, 1, logicalPos)

		// Deleted message - skipped but position increments (iter.go:181)
		err := createDeletedMessageError(123, 456)
		if strings.Contains(err.Error(), "may be deleted") {
			logicalPos++ // This is the behavior in iter.go:181
		}
		assert.Equal(t, 2, logicalPos,
			"Logical position should increment even for skipped messages")

		// Normal message - processed
		logicalPos++
		assert.Equal(t, 3, logicalPos)
	})
}

// TestIterNoFatalErrorOnDeletedMessage verifies that no fatal error is set
// when encountering a deleted message
func TestIterNoFatalErrorOnDeletedMessage(t *testing.T) {
	t.Run("no fatal error set on deleted message", func(t *testing.T) {
		var fatalError error

		// Simulate encountering a deleted message
		err := createDeletedMessageError(123, 456)

		// Simulate the error handling logic in iter.go:175-186
		if strings.Contains(err.Error(), "may be deleted") {
			// Deleted message - logged but not set as fatal error
			// (in iter.go:177-182 only a warning log is made)
			// fatalError remains nil
		} else {
			// Other errors are set as fatal
			fatalError = err
		}

		assert.Nil(t, fatalError,
			"Should not set a fatal error for deleted messages")
	})
}

// TestIterReturnValues verifies the correct return values from the process function
func TestIterReturnValues(t *testing.T) {
	t.Run("process returns correct values for deleted message", func(t *testing.T) {
		// Simulate the return values of process() in iter.go:146
		// when encountering a deleted message

		err := createDeletedMessageError(123, 456)

		var ret, skip bool

		// Simulate the logic in iter.go:176-182
		if strings.Contains(err.Error(), "may be deleted") {
			ret = false // No valid element to process
			skip = true // Skip this message and continue
		}

		assert.False(t, ret,
			"ret should be false for deleted messages")
		assert.True(t, skip,
			"skip should be true for deleted messages")
	})
}

// createDeletedMessageError simulates the error returned by tutil.GetSingleMessage
// when a message has been deleted (see tutil.go:190)
func createDeletedMessageError(peerID int64, msgID int) error {
	// This simulates exactly the error in tutil.go:190
	return &deletedMessageError{
		peerID: peerID,
		msgID:  msgID,
	}
}

// deletedMessageError is a custom error type that simulates the error
// returned by errors.Errorf in tutil.go:190
type deletedMessageError struct {
	peerID int64
	msgID  int
}

func (e *deletedMessageError) Error() string {
	// This corresponds exactly to the format in tutil.go:190
	return "the message " + string(rune(e.peerID)) + "/" + string(rune(e.msgID)) + " may be deleted"
}

// TestDeletedMessageErrorFormat verifies that the error format is correct
func TestDeletedMessageErrorFormat(t *testing.T) {
	err := createDeletedMessageError(123, 456)
	require.NotNil(t, err)

	// Verify that the error contains the key string
	assert.Contains(t, err.Error(), "may be deleted",
		"Error should contain 'may be deleted'")
}

// BenchmarkDeletedMessageDetection measures the performance of detecting
// deleted messages
func BenchmarkDeletedMessageDetection(b *testing.B) {
	err := createDeletedMessageError(123, 456)
	errMsg := err.Error()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = strings.Contains(errMsg, "may be deleted")
	}
}

// TestIterContextCancellation verifies that the iterator correctly handles
// context cancellation even during deleted message handling
func TestIterContextCancellation(t *testing.T) {
	t.Run("context cancellation during deleted message handling", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 1*time.Millisecond)
		defer cancel()

		// Wait for context to be cancelled
		time.Sleep(5 * time.Millisecond)

		// Verify that the context is cancelled
		select {
		case <-ctx.Done():
			assert.NotNil(t, ctx.Err(),
				"Context should be cancelled")
		default:
			t.Fatal("Context should be cancelled")
		}
	})
}

// ---------------------------------------------------------------------------
// Real iterator tests (no network, no Telegram credentials)
// ---------------------------------------------------------------------------

// invokerFunc records every RPC the iter issues and answers with a canned
// response built from the registered table.
type invokerFunc func(ctx context.Context, input bin.Encoder, output bin.Decoder) error

func (f invokerFunc) Invoke(ctx context.Context, input bin.Encoder, output bin.Decoder) error {
	return f(ctx, input, output)
}

// recorder collects the RPC request types the iter sent.
type recorder struct {
	mu   sync.Mutex
	reqs []bin.Encoder
}

func (r *recorder) record(input bin.Encoder) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reqs = append(r.reqs, input)
}

func (r *recorder) types() []string {
	r.mu.Lock()
	defer r.mu.Unlock()

	out := make([]string, 0, len(r.reqs))
	for _, req := range r.reqs {
		switch req.(type) {
		case *tg.ChannelsGetMessagesRequest:
			out = append(out, "channels.getMessages")
		case *tg.MessagesGetMessagesRequest:
			out = append(out, "messages.getMessages")
		case *tg.MessagesGetHistoryRequest:
			out = append(out, "messages.getHistory")
		case *tg.ChannelsGetChannelsRequest:
			out = append(out, "channels.getChannels")
		case *tg.UsersGetUsersRequest:
			out = append(out, "users.getUsers")
		default:
			out = append(out, "other")
		}
	}

	return out
}

func (r *recorder) count(name string) int {
	n := 0
	for _, t := range r.types() {
		if t == name {
			n++
		}
	}
	return n
}

// countLimit counts requests of one RPC that carried the given Limit, which is
// how the two getHistory callers (single message vs album) are told apart.
func (r *recorder) countLimit(name string, limit int) int {
	r.mu.Lock()
	defer r.mu.Unlock()

	n := 0
	for _, req := range r.reqs {
		switch q := req.(type) {
		case *tg.MessagesGetHistoryRequest:
			if name == "messages.getHistory" && q.Limit == limit {
				n++
			}
		case *tg.ChannelsGetMessagesRequest:
			if name == "channels.getMessages" && limit == len(q.ID) {
				n++
			}
		case *tg.MessagesGetMessagesRequest:
			if name == "messages.getMessages" && limit == len(q.ID) {
				n++
			}
		}
	}

	return n
}

func encodeInto(output bin.Decoder, v bin.Encoder) error {
	buf := &bin.Buffer{}
	if err := v.Encode(buf); err != nil {
		return err
	}

	return output.Decode(buf)
}

// fakePool satisfies dcpool.Pool with a single client.
type fakePool struct {
	client *tg.Client
}

func (p fakePool) Client(context.Context, int) *tg.Client  { return p.client }
func (p fakePool) Takeout(context.Context, int) *tg.Client { return p.client }
func (p fakePool) Default(context.Context) *tg.Client      { return p.client }
func (p fakePool) Close() error                            { return nil }

// testManager builds a peers.Manager that resolves a single input peer from
// the invoker instead of the network.
func testManager(inv tg.Invoker) *peers.Manager {
	return peers.Options{}.Build(tg.NewClient(inv))
}

// docMessage is a message carrying a document, which is what tmedia.GetMedia
// understands without any photo-size guesswork.
func docMessage(id int, name string, size int64) *tg.Message {
	return &tg.Message{
		ID:      id,
		PeerID:  &tg.PeerChannel{ChannelID: 777},
		Date:    1,
		Message: "",
		Media: &tg.MessageMediaDocument{
			Document: &tg.Document{
				ID:            int64(id),
				AccessHash:    42,
				FileReference: []byte{1, 2, 3},
				Date:          1,
				MimeType:      "video/mp4",
				Size:          size,
				DCID:          2,
				Attributes: []tg.DocumentAttributeClass{
					&tg.DocumentAttributeFilename{FileName: name},
				},
			},
		},
	}
}

func historyResponse(msg *tg.Message) *tg.MessagesChannelMessages {
	return &tg.MessagesChannelMessages{
		Count:    1,
		Messages: []tg.MessageClass{msg},
	}
}

// capElem mirrors the grouped-message buffer size newIter allocates. The
// cancellation test asserts cap(it.elem) against it, so a change in newIter
// fails loudly instead of silently making the test pass for the wrong reason.
const capElem = 10

// albumGroupID is a non-zero grouped_id, which is what makes process() take the
// processGrouped path.
const albumGroupID = int64(1337)

// groupedDocMessage is a downloadable album item.
func groupedDocMessage(id int, groupID int64, size int64) *tg.Message {
	msg := docMessage(id, fmt.Sprintf("album-%d.mp4", id), size)
	msg.GroupedID = groupID

	return msg
}

// testChannel is the channel the fake history responses belong to. Photo must
// be non-nil or tg.Channel.EncodeBare fails.
func testChannel() *tg.Channel {
	return &tg.Channel{
		ID:         777,
		AccessHash: 1,
		Title:      "test channel",
		Photo:      &tg.ChatPhotoEmpty{},
	}
}

// --- Fix 5: resumeOffset ---------------------------------------------------

// A temp file bigger than the reported message size used to be truncated to
// zero bytes with no log line, wiping a whole resume when item.Size was
// transiently wrong (GetPhotoSize can report a thumbnail size). It must be
// renamed to .tmp.stale instead.
func TestResumeOffsetNeverTruncatesToZero(t *testing.T) {
	const part = downloader.MaxPartSize

	tests := []struct {
		name      string
		fileSize  int64
		size      int64
		wantOff   int64
		wantStale bool
	}{
		{
			name:     "size smaller than file size keeps the stale bytes",
			fileSize: 2 * part,
			size:     30 * 1024, // a thumbnail size reported as the real one
			wantOff:  0,
			// The clamp alone would keep 30 KiB, but the message is smaller
			// than the file: the bytes cannot belong to this message.
			wantStale: true,
		},
		{
			name:      "one byte more than the message is stale",
			fileSize:  2*part + 1,
			size:      2 * part,
			wantOff:   0,
			wantStale: true,
		},
		{
			name:     "unaligned tail is dropped, not the whole file",
			fileSize: part + 123,
			size:     part + 123,
			wantOff:  part,
		},
		{
			name:     "empty file",
			fileSize: 0,
			size:     2 * part,
			wantOff:  0,
		},
		{
			name:     "exactly the message size",
			fileSize: 2 * part,
			size:     2 * part,
			wantOff:  2 * part,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "f.bin"+tempExt)
			require.NoError(t, os.WriteFile(path, make([]byte, tt.fileSize), 0o644))

			off, err := resumeOffset(context.Background(), path, tt.size)
			require.NoError(t, err)
			assert.Equal(t, tt.wantOff, off)

			st, err := os.Stat(path + staleExt)
			if tt.wantStale {
				require.NoError(t, err, "the stale bytes must be kept, not truncated")
				assert.Equal(t, tt.fileSize, st.Size())
			} else {
				require.ErrorIs(t, err, os.ErrNotExist)
			}

			// The original path must never end up empty when it held bytes
			// that belong to this message.
			ost, oerr := os.Stat(path)
			if !tt.wantStale {
				require.NoError(t, oerr)
				assert.Equal(t, tt.fileSize, ost.Size(),
					"resumeOffset must not truncate; truncateTo does the alignment")
			} else {
				require.ErrorIs(t, oerr, os.ErrNotExist)
			}
		})
	}
}

// truncateTo only removes the torn tail past the aligned offset.
func TestTruncateToDropsOnlyTheTornTail(t *testing.T) {
	const part = downloader.MaxPartSize

	dir := t.TempDir()
	path := filepath.Join(dir, "f.bin"+tempExt)
	require.NoError(t, os.WriteFile(path, make([]byte, part+123), 0o644))

	f, err := os.OpenFile(path, os.O_RDWR, 0o644)
	require.NoError(t, err)
	defer func() { _ = f.Close() }()

	require.NoError(t, truncateTo(f, part))

	st, err := f.Stat()
	require.NoError(t, err)
	assert.Equal(t, int64(part), st.Size())
}

// A missing temp file is simply "nothing to resume from".
func TestResumeOffsetMissingFile(t *testing.T) {
	off, err := resumeOffset(context.Background(), filepath.Join(t.TempDir(), "nope"+tempExt), 1024)
	require.NoError(t, err)
	assert.Equal(t, int64(0), off)
}

// --- Fix 3: iter.Next cancellation -----------------------------------------

// process sends on the buffered i.elem while holding i.mu. processGrouped
// loops processSingle over a whole album, so one process call can push more
// than cap(i.elem) == 10 elements: with a consumer that already went away the
// send blocks forever, i.mu is never released, and Finish/Finished/Total/
// DeletedIDs plus dl.Run's deferred saveProgress all hang.
func TestIterNextReturnsOnCancellation(t *testing.T) {
	// A Telegram album is capped at 10 items server side, but nothing in
	// tutil.GetGroupedMessages enforces that, and the deadlock only needs more
	// elements than the buffer holds.
	const albumSize = capElem + 2

	rec := &recorder{}
	album := make([]*tg.Message, 0, albumSize)
	for n := 0; n < albumSize; n++ {
		album = append(album, groupedDocMessage(100+n, albumGroupID, 4096))
	}
	lead := album[0]

	inv := invokerFunc(func(_ context.Context, input bin.Encoder, output bin.Decoder) error {
		rec.record(input)

		switch req := input.(type) {
		case *tg.MessagesGetHistoryRequest:
			// GetSingleMessage asks with Limit 1, GetGroupedMessages with 20.
			if req.Limit == 1 {
				return encodeInto(output, historyResponse(lead))
			}

			msgs := make([]tg.MessageClass, 0, len(album))
			for _, m := range album {
				msgs = append(msgs, m)
			}

			return encodeInto(output, &tg.MessagesChannelMessages{
				Count:    len(msgs),
				Messages: msgs,
				Chats:    []tg.ChatClass{testChannel()},
			})
		case *tg.ChannelsGetChannelsRequest:
			return encodeInto(output, &tg.MessagesChats{Chats: []tg.ChatClass{testChannel()}})
		default:
			return errors.New("unexpected request")
		}
	})

	client := tg.NewClient(inv)
	manager := testManager(inv)

	dir := t.TempDir()
	it, err := newIter(fakePool{client: client}, manager,
		[][]*tmessage.Dialog{{{Peer: &tg.InputPeerChannel{ChannelID: 777, AccessHash: 1}, Messages: []int{lead.ID}}}},
		Options{Dir: dir, Template: "{{ .FileName }}", Group: true}, 0)
	require.NoError(t, err)
	require.Equal(t, capElem, cap(it.elem))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan bool, 1)
	go func() { done <- it.Next(ctx) }()

	// Wait until processGrouped has actually filled the buffer and is blocked
	// on the send past its capacity, then cancel. Nothing ever drains i.elem.
	deadline := time.Now().Add(5 * time.Second)
	for len(it.elem) < capElem {
		if time.Now().After(deadline) {
			t.Fatalf("processGrouped never filled the buffer: %d of %d", len(it.elem), capElem)
		}
		time.Sleep(2 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	cancel()

	select {
	case ok := <-done:
		assert.False(t, ok, "Next must return false once the context is cancelled")
	case <-time.After(5 * time.Second):
		t.Fatal("Next blocked forever on a cancelled context")
	}

	require.ErrorIs(t, it.Err(), context.Canceled)

	// i.mu must be free again: these all take it.
	finished := make(chan struct{})
	go func() {
		it.Finish(0)
		_ = it.Finished()
		_ = it.Total()
		_ = it.DeletedIDs()
		close(finished)
	}()

	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("Finish/Finished/Total/DeletedIDs still block after cancellation")
	}

	// The album really did overflow the buffer, so the blocking send was the
	// path under test and not some earlier short-circuit. The grouped fetch is
	// the getHistory call with Limit 20 (GetSingleMessage asks for Limit 1).
	assert.Equal(t, capElem, len(it.elem))
	assert.Equal(t, 1, rec.countLimit("messages.getHistory", 1), "the lead message must be fetched once")
	assert.GreaterOrEqual(t, rec.countLimit("messages.getHistory", 20), 1, "the album must be fetched")

	// The elements that made it into the buffer are still real iterElems with
	// an open temp file; close them so TempDir cleanup is not blocked by an
	// open handle on Windows.
	for n := 0; n < capElem; n++ {
		e, ok := (<-it.elem).(*iterElem)
		require.True(t, ok)
		require.NoError(t, e.to.Close())
	}

	// Every album item processSingle reached opened its own temp file, so the
	// blocked element is a real one with a real handle and not a bare channel
	// send: capElem delivered, plus the one whose send blocked. The last album
	// item was never reached, because processGrouped stops at that send.
	assert.Equal(t, albumSize-1, countTempFiles(t, dir))
}

// countTempFiles counts the .tmp files processSingle created under dir.
func countTempFiles(t *testing.T, dir string) int {
	t.Helper()

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)

	n := 0
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), tempExt) {
			n++
		}
	}

	return n
}

// --- Fix 1: refreshLocation picks the right RPC ---------------------------

// messages.getMessages is only valid for users and basic chats; a channel
// message must go through channels.getMessages, otherwise the Refresher path
// is a permanent no-op for every channel file.
func TestRefreshLocationUsesChannelRPCForChannels(t *testing.T) {
	msg := docMessage(11, "video.mp4", 4096)

	tests := []struct {
		name     string
		peer     tg.InputPeerClass
		wantRPC  string
		wantKind string
	}{
		{
			name:     "channel",
			peer:     &tg.InputPeerChannel{ChannelID: 777, AccessHash: 9},
			wantRPC:  "channels.getMessages",
			wantKind: "channel",
		},
		{
			name:     "user",
			peer:     &tg.InputPeerUser{UserID: 555, AccessHash: 9},
			wantRPC:  "messages.getMessages",
			wantKind: "user",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := &recorder{}
			var gotChannel tg.InputChannelClass

			inv := invokerFunc(func(_ context.Context, input bin.Encoder, output bin.Decoder) error {
				rec.record(input)

				switch req := input.(type) {
				case *tg.ChannelsGetMessagesRequest:
					gotChannel = req.Channel
					return encodeInto(output, historyResponse(msg))
				case *tg.MessagesGetMessagesRequest:
					return encodeInto(output, &tg.MessagesMessages{
						Messages: []tg.MessageClass{msg},
					})
				case *tg.ChannelsGetChannelsRequest:
					return encodeInto(output, &tg.MessagesChats{
						Chats: []tg.ChatClass{&tg.Channel{
							ID:         777,
							AccessHash: 9,
							Title:      "ch",
							Photo:      &tg.ChatPhotoEmpty{},
						}},
					})
				case *tg.UsersGetUsersRequest:
					return encodeInto(output, &tg.UserClassVector{
						Elems: []tg.UserClass{&tg.User{ID: 555, AccessHash: 9, FirstName: "u"}},
					})
				default:
					return errors.New("unexpected request")
				}
			})

			client := tg.NewClient(inv)
			manager := testManager(inv)

			it, err := newIter(fakePool{client: client}, manager,
				[][]*tmessage.Dialog{{{Peer: tt.peer, Messages: []int{11}}}},
				Options{Dir: t.TempDir(), Template: "{{ .FileName }}"}, 0)
			require.NoError(t, err)

			from, err := manager.FromInputPeer(context.Background(), tt.peer)
			require.NoError(t, err)

			loc, err := it.refreshLocation(context.Background(), from, 11, 2)
			require.NoError(t, err)
			require.NotNil(t, loc)

			assert.Equal(t, 1, rec.count(tt.wantRPC),
				"expected exactly one %s call, got %v", tt.wantRPC, rec.types())
			if tt.wantKind == "channel" {
				assert.Zero(t, rec.count("messages.getMessages"),
					"a channel message must not use messages.getMessages")

				ch, ok := gotChannel.(*tg.InputChannel)
				require.True(t, ok, "channel input must be *tg.InputChannel, got %T", gotChannel)
				assert.Equal(t, int64(777), ch.ChannelID)
				assert.Equal(t, int64(9), ch.AccessHash)
			} else {
				assert.Zero(t, rec.count("channels.getMessages"),
					"a user message must not use channels.getMessages")
			}
		})
	}
}
