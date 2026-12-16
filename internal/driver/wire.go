package driver

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

const (
	maxTotalLen = 32 << 20

	KindReq   = "req"
	KindResp  = "resp"
	KindEvent = "event"
)

type WireHeader struct {
	Kind         string          `json:"kind"`
	ID           uint64          `json:"id,omitempty"`
	Method       string          `json:"method,omitempty"`
	Params       json.RawMessage `json:"params,omitempty"`
	Result       json.RawMessage `json:"result,omitempty"`
	Error        string          `json:"error,omitempty"`
	FrameLengths []int           `json:"frame_lengths,omitempty"`
}

// EncodeFrame serializes a length-prefixed binary frame:
// [uint32 BE totalLen][uint32 BE headerLen][JSON header][raw payload]
// where totalLen = 4 + headerLen + len(payload).
func EncodeFrame(header WireHeader, payload []byte) ([]byte, error) {
	headerBytes, err := json.Marshal(header)
	if err != nil {
		return nil, fmt.Errorf("marshal wire header: %w", err)
	}

	totalLen := uint64(4) + uint64(len(headerBytes)) + uint64(len(payload))
	if totalLen > maxTotalLen {
		return nil, fmt.Errorf("frame total length %d exceeds max %d", totalLen, maxTotalLen)
	}

	buf := make([]byte, 4+totalLen)
	binary.BigEndian.PutUint32(buf[0:4], uint32(totalLen))
	binary.BigEndian.PutUint32(buf[4:8], uint32(len(headerBytes)))
	copy(buf[8:8+len(headerBytes)], headerBytes)
	copy(buf[8+len(headerBytes):], payload)
	return buf, nil
}

// ReadFrame reads a single length-prefixed binary frame from r.
func ReadFrame(r io.Reader) (WireHeader, []byte, error) {
	var lenBuf [4]byte
	if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
		return WireHeader{}, nil, err
	}

	totalLen := binary.BigEndian.Uint32(lenBuf[:])
	if totalLen < 4 {
		return WireHeader{}, nil, fmt.Errorf("invalid frame total length: %d", totalLen)
	}
	if totalLen > maxTotalLen {
		return WireHeader{}, nil, fmt.Errorf("frame total length %d exceeds max %d", totalLen, maxTotalLen)
	}

	body := make([]byte, totalLen)
	if _, err := io.ReadFull(r, body); err != nil {
		if errors.Is(err, io.EOF) {
			return WireHeader{}, nil, io.ErrUnexpectedEOF
		}
		return WireHeader{}, nil, err
	}

	headerLen := binary.BigEndian.Uint32(body[0:4])
	if headerLen == 0 || uint64(4)+uint64(headerLen) > uint64(totalLen) {
		return WireHeader{}, nil, fmt.Errorf("invalid header length %d for total length %d", headerLen, totalLen)
	}

	var header WireHeader
	if err := json.Unmarshal(body[4:4+headerLen], &header); err != nil {
		return WireHeader{}, nil, fmt.Errorf("unmarshal wire header: %w", err)
	}

	var payload []byte
	if uint32(4)+headerLen < totalLen {
		payload = body[4+headerLen:]
	}
	return header, payload, nil
}

// SplitPayload slices a concatenated binary payload according to lengths.
func SplitPayload(payload []byte, lengths []int) ([][]byte, error) {
	if len(lengths) == 0 {
		if len(payload) == 0 {
			return nil, nil
		}
		return nil, fmt.Errorf("payload has %d bytes but frame_lengths is empty", len(payload))
	}

	frames := make([][]byte, 0, len(lengths))
	offset := 0
	for i, n := range lengths {
		if n < 0 {
			return nil, fmt.Errorf("negative frame length at index %d: %d", i, n)
		}
		if offset+n > len(payload) {
			return nil, fmt.Errorf("truncated payload at frame %d: need %d bytes, have %d", i, offset+n, len(payload))
		}
		frames = append(frames, payload[offset:offset+n])
		offset += n
	}
	if offset != len(payload) {
		return nil, fmt.Errorf("payload length mismatch: consumed %d of %d bytes", offset, len(payload))
	}
	return frames, nil
}
