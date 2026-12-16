package main

import (
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"
)

type previewFrame struct {
	data []byte
	seq  uint64
}

type PreviewHub struct {
	mu          sync.RWMutex
	latest      previewFrame
	subscribers map[chan previewFrame]struct{}
	closed      bool
}

func NewPreviewHub() *PreviewHub {
	return &PreviewHub{
		subscribers: make(map[chan previewFrame]struct{}),
	}
}

func (h *PreviewHub) Publish(jpeg []byte, seq uint64) {
	if len(jpeg) == 0 {
		return
	}
	copied := make([]byte, len(jpeg))
	copy(copied, jpeg)

	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	if seq <= h.latest.seq {
		seq = h.latest.seq + 1
	}
	frame := previewFrame{data: copied, seq: seq}
	h.latest = frame

	for ch := range h.subscribers {
		select {
		case ch <- frame:
		default:
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- frame:
			default:
			}
		}
	}
	h.mu.Unlock()
}

func (h *PreviewHub) Latest() ([]byte, uint64) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.latest.data, h.latest.seq
}

func (h *PreviewHub) Subscribe() (<-chan previewFrame, func()) {
	ch := make(chan previewFrame, 1)

	h.mu.Lock()
	if h.closed {
		close(ch)
		h.mu.Unlock()
		return ch, func() {}
	}
	h.subscribers[ch] = struct{}{}
	if len(h.latest.data) > 0 {
		ch <- h.latest
	}
	h.mu.Unlock()

	var once sync.Once
	unsubscribe := func() {
		once.Do(func() {
			h.mu.Lock()
			delete(h.subscribers, ch)
			h.mu.Unlock()
		})
	}
	return ch, unsubscribe
}

func (h *PreviewHub) Close() {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	for ch := range h.subscribers {
		close(ch)
		delete(h.subscribers, ch)
	}
	h.mu.Unlock()
}

func writeJPEGFrame(w http.ResponseWriter, r *http.Request, data []byte, seq uint64) {
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	w.Header().Set("X-Frame-Seq", strconv.FormatUint(seq, 10))
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(data)
	}
}

func (h *PreviewHub) ServeLatestFrame(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	q := r.URL.Query()
	if !q.Has("after") {
		data, seq := h.Latest()
		if len(data) == 0 {
			w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		writeJPEGFrame(w, r, data, seq)
		return
	}

	after, err := strconv.ParseUint(q.Get("after"), 10, 64)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	waitMs := 2000
	if q.Has("wait_ms") {
		parsed, err := strconv.Atoi(q.Get("wait_ms"))
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if parsed < 0 {
			parsed = 0
		} else if parsed > 5000 {
			parsed = 5000
		}
		waitMs = parsed
	}

	if data, seq := h.Latest(); len(data) > 0 && seq > after {
		writeJPEGFrame(w, r, data, seq)
		return
	}
	if waitMs == 0 {
		w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
		w.WriteHeader(http.StatusNoContent)
		return
	}

	frames, unsubscribe := h.Subscribe()
	defer unsubscribe()

	timer := time.NewTimer(time.Duration(waitMs) * time.Millisecond)
	defer timer.Stop()

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
			w.WriteHeader(http.StatusNoContent)
			return
		case frame, ok := <-frames:
			if !ok {
				w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
				w.WriteHeader(http.StatusNoContent)
				return
			}
			if frame.seq > after && len(frame.data) > 0 {
				writeJPEGFrame(w, r, frame.data, frame.seq)
				return
			}
		}
	}
}

func (h *PreviewHub) ServeMJPEG(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary=frame")
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	w.Header().Set("Pragma", "no-cache")
	w.WriteHeader(http.StatusOK)

	flusher, _ := w.(http.Flusher)
	if flusher != nil {
		flusher.Flush()
	}

	frames, unsubscribe := h.Subscribe()
	defer unsubscribe()

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case frame, ok := <-frames:
			if !ok {
				return
			}
			header := fmt.Sprintf("--frame\r\nContent-Type: image/jpeg\r\nContent-Length: %d\r\nX-Frame-Seq: %d\r\n\r\n", len(frame.data), frame.seq)
			if _, err := w.Write([]byte(header)); err != nil {
				return
			}
			if _, err := w.Write(frame.data); err != nil {
				return
			}
			if _, err := w.Write([]byte("\r\n")); err != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
	}
}
