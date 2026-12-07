//go:build unit

package service

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"testing"

	"github.com/stretchr/testify/require"
)

func buildBedrockPrelude(totalLength, headersLength uint32) []byte {
	var buf [12]byte
	binary.BigEndian.PutUint32(buf[0:4], totalLength)
	binary.BigEndian.PutUint32(buf[4:8], headersLength)
	binary.BigEndian.PutUint32(buf[8:12], crc32.Checksum(buf[0:8], crc32IEEETable))
	return buf[:]
}

func TestBedrockEventStreamDecoderRejectsInvalidLengthsBeforeAllocating(t *testing.T) {
	tests := []struct {
		name          string
		totalLength   uint32
		headersLength uint32
		wantErr       string
	}{
		{
			name:          "headers_exceed_total_length",
			totalLength:   32,
			headersLength: 17,
			wantErr:       "headers_length=17",
		},
		{
			name:          "headers_exceed_aws_limit",
			totalLength:   bedrockEventStreamMaxHeadersLength + 64,
			headersLength: bedrockEventStreamMaxHeadersLength + 1,
			wantErr:       "headers_length=",
		},
		{
			name:          "payload_exceeds_aws_limit",
			totalLength:   bedrockEventStreamMaxPayloadLength + 17,
			headersLength: 0,
			wantErr:       "payload too large",
		},
		{
			name:          "crafted_4gib_prelude",
			totalLength:   0xffffffff,
			headersLength: 0,
			wantErr:       "payload too large",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dec := newBedrockEventStreamDecoder(bytes.NewReader(buildBedrockPrelude(tc.totalLength, tc.headersLength)))
			payload, err := dec.Decode()
			require.Nil(t, payload)
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.wantErr)
		})
	}
}
