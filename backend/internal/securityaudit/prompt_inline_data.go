package securityaudit

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	_ "image/jpeg"
	_ "image/png"
	"regexp"
	"strings"

	_ "golang.org/x/image/webp"
)

const (
	// promptInlineImagePlaceholder replaces a stripped base64 image payload.
	// The data URI header stays in place so nothing but verified image bytes
	// leaves the scan.
	promptInlineImagePlaceholder = "[image data omitted]"

	// promptInlineImageMinPayloadChars keeps short payloads in the scan. Only
	// large blobs threaten the shared audit deadline, and a short run of
	// base64-alphabet characters is cheap to scan as ordinary text.
	promptInlineImageMinPayloadChars = 256

	// promptInlineImageMaxDecodedBytes caps inline base64 decoding before full
	// raster verification so oversized blobs fail closed (stay in scan) without
	// allocating unbounded heap memory.
	promptInlineImageMaxDecodedBytes = 10 << 20 // 10 MiB

	// promptInlineImageMaxDimension and promptInlineImageMaxPixels bound
	// image.Decode allocations against decompression bombs while covering
	// high-resolution screenshots (up to 5K Retina).
	promptInlineImageMaxDimension = 8192
	promptInlineImageMaxPixels    = 16 << 20 // 16,777,216 pixels

	// promptInlineImageMaxGIFFrames caps animated GIF decoding work and memory.
	promptInlineImageMaxGIFFrames = 128

	// promptInlineImageMaxMetadataBytes bounds legitimate binary metadata
	// segments (e.g. ICC profiles / EXIF) so ancillary chunks cannot be abused
	// to smuggle large hidden payloads past prompt audit.
	promptInlineImageMaxMetadataBytes = 64 << 10 // 64 KiB
)

// inlineImageDataURIPattern finds base64 image data URI candidates embedded in
// plain text, including the JSON-escaped form where "/" is written as "\/".
// Only the header is case-insensitive. The payload (group 1) is limited to the
// standard base64 alphabet with padding only at the end, so prose with spaces
// or punctuation is never captured.
var inlineImageDataURIPattern = regexp.MustCompile(
	`(?i:data:image(?:/|\\/)[a-z0-9][a-z0-9.+-]*(?:;[a-z0-9._+-]+=[a-z0-9._+-]*)*;base64,)[ \t\r\n]*((?:[A-Za-z0-9+/]|\\/)+={0,2})`,
)

// sanitizePromptAuditText prepares one extracted text segment for the prompt
// guard. A base64 payload is replaced by a placeholder only when it decodes,
// as a whole, to a verified PNG/JPEG/GIF/WEBP raster image with valid pixel
// data, safe bounds, no 16-bit/SVG content, and no trailing/comment smuggling.
// Structured input_image parts are already skipped during extraction. The
// data URI header and everything that is not a verified image stays in the
// scan, and the text is never truncated: an over-long prompt keeps the
// existing fail-closed timeout path.
func sanitizePromptAuditText(value string) string {
	if len(value) < promptInlineImageMinPayloadChars || !containsASCIIFold(value, ";base64,") {
		return value
	}
	matches := inlineImageDataURIPattern.FindAllStringSubmatchIndex(value, -1)
	if len(matches) == 0 {
		return value
	}
	var out strings.Builder
	last := 0
	for _, match := range matches {
		headerStart, payloadStart, payloadEnd := match[0], match[2], match[3]
		if payloadStart < 0 || containsASCIIFold(value[headerStart:payloadStart], "svg") {
			continue
		}
		if !inlineBase64PayloadIsImage(value[payloadStart:payloadEnd]) {
			continue
		}
		if last == 0 {
			// Estimate final size excluding stripped payloads to avoid repeated growth.
			out.Grow(len(value) - (payloadEnd - payloadStart) + len(promptInlineImagePlaceholder))
		}
		_, _ = out.WriteString(value[last:payloadStart])
		_, _ = out.WriteString(promptInlineImagePlaceholder)
		last = payloadEnd
	}
	if last == 0 {
		return value
	}
	_, _ = out.WriteString(value[last:])
	return out.String()
}

// containsASCIIFold reports whether s contains lowerNeedle (which must be
// lowercase ASCII) using ASCII case-insensitive matching with zero allocations.
func containsASCIIFold(s, lowerNeedle string) bool {
	n := len(lowerNeedle)
	if n == 0 {
		return true
	}
	if len(s) < n {
		return false
	}
	first := lowerNeedle[0]
	for i := 0; i <= len(s)-n; i++ {
		c := s[i]
		if c != first && (c < 'A' || c > 'Z' || c+('a'-'A') != first) {
			continue
		}
		matched := true
		for j := 1; j < n; j++ {
			sc := s[i+j]
			if sc >= 'A' && sc <= 'Z' {
				sc += 'a' - 'A'
			}
			if sc != lowerNeedle[j] {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}

// inlineBase64PayloadIsImage strictly decodes the whole payload under a hard
// byte bound and verifies that it is a real PNG/JPEG/GIF/WEBP raster image via
// container framing checks, image.DecodeConfig dimension/pixel/bit-depth
// guards, and full pixel decoding. Text-based formats such as SVG, 16-bit
// images, fake magic-framed payloads, trailing polyglot bytes, and text/comment
// chunks are rejected so unverified content stays in prompt audit and forensics.
func inlineBase64PayloadIsImage(payload string) bool {
	if len(payload) < promptInlineImageMinPayloadChars {
		return false
	}

	// Fast O(1) signature check on the first 16 unescaped base64 bytes before
	// allocating or scanning the rest of a potentially multi-megabyte payload.
	var headEnc [16]byte
	var headDec [12]byte
	pos := 0
	headEncLen := 0
	for headEncLen < len(headEnc) && pos < len(payload) {
		if payload[pos] == '\\' && pos+1 < len(payload) && payload[pos+1] == '/' {
			headEnc[headEncLen] = '/'
			headEncLen++
			pos += 2
			continue
		}
		headEnc[headEncLen] = payload[pos]
		headEncLen++
		pos++
	}
	if headEncLen < len(headEnc) || headEnc[len(headEnc)-1] == '=' {
		return false
	}
	nHead, err := base64.StdEncoding.Strict().Decode(headDec[:], headEnc[:])
	if err != nil || nHead != len(headDec) {
		return false
	}
	expectedFormat := inlineImageSignatureFormat(headDec[:])
	if expectedFormat == "" {
		return false
	}

	// Quick upper bound check before allocating: even if every byte were escaped
	// as "\/", unescaped base64 length is at least len(payload)/2.
	maxUnescapedBase64 := ((promptInlineImageMaxDecodedBytes + 2) / 3) * 4
	if len(payload)/2 > maxUnescapedBase64 {
		return false
	}

	estDecoded := (len(payload) / 4) * 3
	if estDecoded > promptInlineImageMaxDecodedBytes {
		estDecoded = promptInlineImageMaxDecodedBytes
	}
	if estDecoded < nHead {
		estDecoded = nHead
	}
	decoded := make([]byte, nHead, estDecoded)
	copy(decoded, headDec[:nHead])

	// Stream remaining base64 bytes through fixed stack buffers while enforcing
	// exact strict base64 semantics and the hard decoded size cap.
	var encBuf [4096]byte
	var decBuf [3072]byte
	for pos < len(payload) {
		encLen := 0
		for encLen < len(encBuf) && pos < len(payload) {
			if payload[pos] == '\\' && pos+1 < len(payload) && payload[pos+1] == '/' {
				encBuf[encLen] = '/'
				encLen++
				pos += 2
				continue
			}
			encBuf[encLen] = payload[pos]
			encLen++
			pos++
		}
		if encLen%4 != 0 {
			return false
		}
		// Mid-stream padding is invalid in strict base64.
		if pos < len(payload) && encBuf[encLen-1] == '=' {
			return false
		}
		nDec, err := base64.StdEncoding.Strict().Decode(decBuf[:], encBuf[:encLen])
		if err != nil {
			return false
		}
		if len(decoded)+nDec > promptInlineImageMaxDecodedBytes {
			return false
		}
		decoded = append(decoded, decBuf[:nDec]...)
	}

	return verifyDecodedInlineRasterImage(decoded, expectedFormat)
}

func inlineImageSignatureFormat(head []byte) string {
	switch {
	case bytes.HasPrefix(head, []byte("\x89PNG\r\n\x1a\n")):
		return "png"
	case bytes.HasPrefix(head, []byte{0xff, 0xd8, 0xff}):
		return "jpeg"
	case bytes.HasPrefix(head, []byte("GIF87a")), bytes.HasPrefix(head, []byte("GIF89a")):
		return "gif"
	case len(head) >= 12 && bytes.Equal(head[:4], []byte("RIFF")) && bytes.Equal(head[8:12], []byte("WEBP")):
		return "webp"
	default:
		return ""
	}
}

func verifyDecodedInlineRasterImage(raw []byte, expectedFormat string) bool {
	if len(raw) == 0 || len(raw) > promptInlineImageMaxDecodedBytes {
		return false
	}
	switch expectedFormat {
	case "png":
		if !validateInlinePNGContainer(raw) {
			return false
		}
	case "jpeg":
		if !validateInlineJPEGContainer(raw) {
			return false
		}
	case "gif":
		if !validateInlineGIFContainer(raw) {
			return false
		}
	case "webp":
		if !validateInlineWebPContainer(raw) {
			return false
		}
	default:
		return false
	}

	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || format != expectedFormat {
		return false
	}
	if cfg.Width <= 0 || cfg.Height <= 0 ||
		cfg.Width > promptInlineImageMaxDimension || cfg.Height > promptInlineImageMaxDimension ||
		int64(cfg.Width)*int64(cfg.Height) > promptInlineImageMaxPixels {
		return false
	}
	// Reject 16-bit color models (2x pixel memory amplification).
	switch cfg.ColorModel {
	case color.RGBA64Model, color.NRGBA64Model, color.Gray16Model:
		return false
	}

	if expectedFormat == "gif" {
		br := bytes.NewReader(raw)
		g, err := gif.DecodeAll(br)
		if err != nil || g == nil || len(g.Image) == 0 || br.Len() != 0 {
			return false
		}
		if g.Config.Width != cfg.Width || g.Config.Height != cfg.Height {
			return false
		}
		return true
	}

	img, decodedFormat, err := image.Decode(bytes.NewReader(raw))
	if err != nil || img == nil || decodedFormat != expectedFormat {
		return false
	}
	bounds := img.Bounds()
	return bounds.Dx() == cfg.Width && bounds.Dy() == cfg.Height
}

func validateInlinePNGContainer(raw []byte) bool {
	if len(raw) < 33 || !bytes.HasPrefix(raw, []byte("\x89PNG\r\n\x1a\n")) {
		return false
	}
	pos := 8
	chunkIdx := 0
	sawIDAT := false
	metaBytes := 0
	for pos < len(raw) {
		if len(raw)-pos < 12 {
			return false
		}
		chunkLen := uint64(binary.BigEndian.Uint32(raw[pos : pos+4]))
		if chunkLen > uint64(len(raw)-pos-12) {
			return false
		}
		chunkType := string(raw[pos+4 : pos+8])
		dataStart := pos + 8
		nextPos := pos + 12 + int(chunkLen)

		if chunkIdx == 0 {
			if chunkType != "IHDR" || chunkLen != 13 {
				return false
			}
			// Reject 16-bit PNGs before decode.
			if raw[dataStart+8] == 16 {
				return false
			}
		} else if chunkType == "IHDR" {
			return false
		}

		switch chunkType {
		case "IHDR":
		case "IDAT":
			sawIDAT = true
		case "PLTE":
			if chunkLen == 0 || chunkLen > 768 || chunkLen%3 != 0 {
				return false
			}
		case "IEND":
			return sawIDAT && chunkLen == 0 && nextPos == len(raw)
		case "tRNS", "cHRM", "gAMA", "iCCP", "sBIT", "sRGB", "bKGD", "hIST", "pHYs", "sPLT", "tIME", "eXIf", "cICP", "mDCv", "cLLI":
			metaBytes += int(chunkLen)
			if metaBytes > promptInlineImageMaxMetadataBytes {
				return false
			}
		default:
			// Reject tEXt/zTXt/iTXt and unknown/private chunks so readable or
			// smuggled text payloads stay in prompt audit.
			return false
		}

		pos = nextPos
		chunkIdx++
	}
	return false
}

func validateInlineJPEGContainer(raw []byte) bool {
	if len(raw) < 4 || raw[0] != 0xff || raw[1] != 0xd8 {
		return false
	}
	pos := 2
	sawSOS := false
	metaBytes := 0
	for pos < len(raw) {
		if raw[pos] != 0xff {
			return false
		}
		for pos < len(raw) && raw[pos] == 0xff {
			pos++
		}
		if pos >= len(raw) {
			return false
		}
		marker := raw[pos]
		pos++
		if marker == 0x00 || marker == 0xd8 {
			return false
		}
		if marker == 0xd9 {
			// EOI must terminate the payload with zero trailing bytes.
			return sawSOS && pos == len(raw)
		}
		if marker == 0x01 || (marker >= 0xd0 && marker <= 0xd7) {
			continue
		}
		if len(raw)-pos < 2 {
			return false
		}
		segLen := int(binary.BigEndian.Uint16(raw[pos : pos+2]))
		if segLen < 2 || len(raw)-pos < segLen {
			return false
		}
		segPayload := raw[pos+2 : pos+segLen]
		switch {
		case marker == 0xfe:
			// Reject COM comment segments to block text smuggling.
			return false
		case marker >= 0xe0 && marker <= 0xef:
			if !isAllowedJPEGAppSegment(marker, segPayload) {
				return false
			}
			metaBytes += len(segPayload)
			if metaBytes > promptInlineImageMaxMetadataBytes {
				return false
			}
		}
		pos += segLen
		if marker == 0xda {
			sawSOS = true
			// Scan entropy-coded bytes until the next real JPEG marker.
			for pos < len(raw) {
				if raw[pos] != 0xff {
					pos++
					continue
				}
				ffStart := pos
				for pos < len(raw) && raw[pos] == 0xff {
					pos++
				}
				if pos >= len(raw) {
					return false
				}
				next := raw[pos]
				if next == 0x00 || (next >= 0xd0 && next <= 0xd7) {
					pos++
					continue
				}
				pos = ffStart
				break
			}
		}
	}
	return false
}

func isAllowedJPEGAppSegment(marker byte, payload []byte) bool {
	switch marker {
	case 0xe0: // APP0 (JFIF/JFXX)
		return bytes.HasPrefix(payload, []byte("JFIF\x00")) || bytes.HasPrefix(payload, []byte("JFXX\x00"))
	case 0xe1: // APP1 (binary Exif only; reject plaintext XMP XML)
		return bytes.HasPrefix(payload, []byte("Exif\x00\x00"))
	case 0xe2: // APP2 (ICC color profile)
		return bytes.HasPrefix(payload, []byte("ICC_PROFILE\x00"))
	case 0xee: // APP14 (Adobe color transform)
		return bytes.HasPrefix(payload, []byte("Adobe"))
	default:
		return false
	}
}

func validateInlineGIFContainer(raw []byte) bool {
	if len(raw) < 14 || (!bytes.HasPrefix(raw, []byte("GIF87a")) && !bytes.HasPrefix(raw, []byte("GIF89a"))) {
		return false
	}
	lsdW := int(binary.LittleEndian.Uint16(raw[6:8]))
	lsdH := int(binary.LittleEndian.Uint16(raw[8:10]))
	if lsdW <= 0 || lsdH <= 0 ||
		lsdW > promptInlineImageMaxDimension || lsdH > promptInlineImageMaxDimension ||
		int64(lsdW)*int64(lsdH) > promptInlineImageMaxPixels {
		return false
	}
	pos := 13
	if raw[10]&0x80 != 0 {
		pos += 3 * (1 << ((raw[10] & 0x07) + 1))
	}
	if pos >= len(raw) {
		return false
	}

	frames := 0
	var totalFramePixels int64
	metaBytes := 0
	for pos < len(raw) {
		b := raw[pos]
		pos++
		switch b {
		case 0x3b: // GIF trailer
			return frames > 0 && pos == len(raw)
		case 0x2c: // Image descriptor
			if len(raw)-pos < 9 {
				return false
			}
			frameW := int(binary.LittleEndian.Uint16(raw[pos+4 : pos+6]))
			frameH := int(binary.LittleEndian.Uint16(raw[pos+6 : pos+8]))
			packed := raw[pos+8]
			pos += 9
			if frameW <= 0 || frameH <= 0 ||
				frameW > promptInlineImageMaxDimension || frameH > promptInlineImageMaxDimension {
				return false
			}
			frames++
			if frames > promptInlineImageMaxGIFFrames {
				return false
			}
			totalFramePixels += int64(frameW) * int64(frameH)
			if totalFramePixels > int64(promptInlineImageMaxPixels)*4 {
				return false
			}
			if packed&0x80 != 0 {
				pos += 3 * (1 << ((packed & 0x07) + 1))
			}
			if pos >= len(raw) {
				return false
			}
			pos++ // LZW minimum code size
			nextPos, _, ok := skipGIFSubBlocks(raw, pos)
			if !ok {
				return false
			}
			pos = nextPos
		case 0x21: // Extension introducer
			if pos >= len(raw) {
				return false
			}
			label := raw[pos]
			pos++
			switch label {
			case 0xf9: // Graphic Control Extension
				nextPos, nBytes, ok := skipGIFSubBlocks(raw, pos)
				if !ok || nBytes > 16 {
					return false
				}
				pos = nextPos
			case 0xff: // Application Extension (allow only standard animation loop tags)
				if len(raw)-pos < 12 || raw[pos] != 11 {
					return false
				}
				appID := raw[pos+1 : pos+12]
				if !bytes.Equal(appID, []byte("NETSCAPE2.0")) && !bytes.Equal(appID, []byte("ANIMEXTS1.0")) {
					return false
				}
				nextPos, nBytes, ok := skipGIFSubBlocks(raw, pos)
				if !ok {
					return false
				}
				metaBytes += nBytes
				if metaBytes > promptInlineImageMaxMetadataBytes {
					return false
				}
				pos = nextPos
			default:
				// Reject Comment (0xfe), Plain Text (0x01), and unknown extensions.
				return false
			}
		default:
			return false
		}
	}
	return false
}

func skipGIFSubBlocks(raw []byte, pos int) (int, int, bool) {
	total := 0
	for pos < len(raw) {
		size := int(raw[pos])
		pos++
		if size == 0 {
			return pos, total, true
		}
		if len(raw)-pos < size {
			return 0, 0, false
		}
		pos += size
		total += size
	}
	return 0, 0, false
}

func validateInlineWebPContainer(raw []byte) bool {
	if len(raw) < 20 || !bytes.Equal(raw[:4], []byte("RIFF")) || !bytes.Equal(raw[8:12], []byte("WEBP")) {
		return false
	}
	riffSize := uint64(binary.LittleEndian.Uint32(raw[4:8]))
	if riffSize != uint64(len(raw)-8) {
		return false
	}
	pos := 12
	sawImageChunk := false
	metaBytes := 0
	for pos < len(raw) {
		if len(raw)-pos < 8 {
			return false
		}
		fourCC := string(raw[pos : pos+4])
		chunkSize := uint64(binary.LittleEndian.Uint32(raw[pos+4 : pos+8]))
		paddedSize := chunkSize + (chunkSize & 1)
		if paddedSize > uint64(len(raw)-pos-8) {
			return false
		}
		if chunkSize&1 == 1 && raw[pos+8+int(chunkSize)] != 0 {
			return false
		}
		switch fourCC {
		case "VP8 ", "VP8L":
			sawImageChunk = true
		case "VP8X", "ALPH":
		case "ICCP", "EXIF":
			metaBytes += int(chunkSize)
			if metaBytes > promptInlineImageMaxMetadataBytes {
				return false
			}
		default:
			// Reject XMP and unknown chunks.
			return false
		}
		pos += 8 + int(paddedSize)
	}
	return sawImageChunk && pos == len(raw)
}
