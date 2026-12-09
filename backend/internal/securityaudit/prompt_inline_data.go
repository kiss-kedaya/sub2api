package securityaudit

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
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

	// Request-level aggregate decode budgets bound synchronous CPU and heap
	// work across all inline data:image candidates within one prompt snapshot.
	// Candidates beyond budget fail closed and stay intact in Prompt Audit and
	// FullPrompt.
	promptInlineImageMaxRequestDecodedBytes = 20 << 20 // 20 MiB total decoded bytes
	promptInlineImageMaxRequestPixels       = 32 << 20 // 32M total decoded pixels
	promptInlineImageMaxRequestCandidates   = 16       // max decoded candidates per request

	// Exif TIFF validation bounds.
	promptInlineImageMaxExifIFDs         = 8
	promptInlineImageMaxExifEntries      = 256
	promptInlineImageMaxExifZeroGapBytes = 16
)

type inlineImageDecodeBudget struct {
	remainingBytes      int
	remainingPixels     int64
	remainingCandidates int
}

func newInlineImageDecodeBudget() *inlineImageDecodeBudget {
	return &inlineImageDecodeBudget{
		remainingBytes:      promptInlineImageMaxRequestDecodedBytes,
		remainingPixels:     promptInlineImageMaxRequestPixels,
		remainingCandidates: promptInlineImageMaxRequestCandidates,
	}
}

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
	return sanitizePromptAuditTextWithBudget(value, newInlineImageDecodeBudget())
}

func sanitizePromptAuditTextWithBudget(value string, budget *inlineImageDecodeBudget) string {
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
		if payloadStart < 0 || isSVGInlineImageMediaSubtype(value[headerStart:payloadStart]) {
			continue
		}
		if !inlineBase64PayloadIsImageWithBudget(value[payloadStart:payloadEnd], budget) {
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

// isSVGInlineImageMediaSubtype checks only the declared media subtype after
// "data:image/" (or JSON-escaped "data:image\/") so parameter values such as
// ";name=svg-preview.png" on a real PNG are not misclassified as SVG.
func isSVGInlineImageMediaSubtype(header string) bool {
	if len(header) <= len("data:image/") {
		return false
	}
	rest := header[len("data:image"):]
	switch {
	case strings.HasPrefix(rest, `\/`):
		rest = rest[2:]
	case strings.HasPrefix(rest, "/"):
		rest = rest[1:]
	default:
		return false
	}
	if sep := strings.IndexByte(rest, ';'); sep >= 0 {
		rest = rest[:sep]
	}
	subtype := strings.ToLower(strings.TrimSpace(rest))
	return subtype == "svg" || subtype == "svg+xml" || strings.HasPrefix(subtype, "svg+")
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

// inlineBase64PayloadIsImageWithBudget strictly decodes the whole payload under
// a hard byte bound and optional per-request decode budget, verifying that it
// is a real PNG/JPEG/GIF/WEBP raster image via container framing checks,
// image.DecodeConfig dimension/pixel/bit-depth guards, and full pixel decoding.
// Text-based formats such as SVG, 16-bit images, fake magic-framed payloads,
// trailing polyglot bytes, and text/comment chunks are rejected so unverified
// content stays in prompt audit and forensics.
func inlineBase64PayloadIsImageWithBudget(payload string, budget *inlineImageDecodeBudget) bool {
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

	maxDecodedBytes := promptInlineImageMaxDecodedBytes
	if budget != nil {
		if budget.remainingCandidates <= 0 || budget.remainingBytes <= 0 || budget.remainingPixels <= 0 {
			return false
		}
		budget.remainingCandidates--
		if budget.remainingBytes < maxDecodedBytes {
			maxDecodedBytes = budget.remainingBytes
		}
	}

	// Quick upper bound check before allocating: even if every byte were escaped
	// as "\/", unescaped base64 length is at least len(payload)/2.
	maxUnescapedBase64 := ((maxDecodedBytes + 2) / 3) * 4
	if len(payload)/2 > maxUnescapedBase64 {
		return false
	}

	estDecoded := (len(payload) / 4) * 3
	if estDecoded > maxDecodedBytes {
		estDecoded = maxDecodedBytes
	}
	if estDecoded < nHead {
		estDecoded = nHead
	}
	decoded := make([]byte, nHead, estDecoded)
	copy(decoded, headDec[:nHead])
	defer func() {
		if budget != nil {
			budget.remainingBytes -= len(decoded)
			if budget.remainingBytes < 0 {
				budget.remainingBytes = 0
			}
		}
	}()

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
		if len(decoded)+nDec > maxDecodedBytes {
			return false
		}
		decoded = append(decoded, decBuf[:nDec]...)
	}

	return verifyDecodedInlineRasterImage(decoded, expectedFormat, budget)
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

func verifyDecodedInlineRasterImage(raw []byte, expectedFormat string, budget *inlineImageDecodeBudget) bool {
	if len(raw) == 0 || len(raw) > promptInlineImageMaxDecodedBytes {
		return false
	}
	var (
		gifFramePixels int64
		vp8xWidth      int
		vp8xHeight     int
	)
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
		var ok bool
		gifFramePixels, ok = validateInlineGIFContainer(raw)
		if !ok {
			return false
		}
	case "webp":
		var ok bool
		vp8xWidth, vp8xHeight, ok = validateInlineWebPContainer(raw)
		if !ok {
			return false
		}
	default:
		return false
	}

	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || format != expectedFormat {
		return false
	}
	if expectedFormat == "webp" && vp8xWidth > 0 && (cfg.Width != vp8xWidth || cfg.Height != vp8xHeight) {
		return false
	}
	pixels := int64(cfg.Width) * int64(cfg.Height)
	if cfg.Width <= 0 || cfg.Height <= 0 ||
		cfg.Width > promptInlineImageMaxDimension || cfg.Height > promptInlineImageMaxDimension ||
		pixels > promptInlineImageMaxPixels {
		return false
	}
	// Reject 16-bit color models (2x pixel memory amplification).
	switch cfg.ColorModel {
	case color.RGBA64Model, color.NRGBA64Model, color.Gray16Model:
		return false
	}

	chargePixels := pixels
	if gifFramePixels > chargePixels {
		chargePixels = gifFramePixels
	}
	if budget != nil {
		if chargePixels > budget.remainingPixels {
			return false
		}
		budget.remainingPixels -= chargePixels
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
	inIDAT := false
	finishedIDAT := false
	metaBytes := 0
	var (
		ihdrW         int
		ihdrH         int
		ihdrColorType byte
		idatBuf       []byte
	)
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
			ihdrW = int(binary.BigEndian.Uint32(raw[dataStart : dataStart+4]))
			ihdrH = int(binary.BigEndian.Uint32(raw[dataStart+4 : dataStart+8]))
			if ihdrW <= 0 || ihdrH <= 0 ||
				ihdrW > promptInlineImageMaxDimension || ihdrH > promptInlineImageMaxDimension ||
				int64(ihdrW)*int64(ihdrH) > promptInlineImageMaxPixels {
				return false
			}
			// Reject 16-bit PNGs before decode.
			if raw[dataStart+8] == 16 {
				return false
			}
			ihdrColorType = raw[dataStart+9]
		} else if chunkType == "IHDR" {
			return false
		}

		if chunkType != "IDAT" && inIDAT {
			finishedIDAT = true
			inIDAT = false
		}

		switch chunkType {
		case "IHDR":
		case "IDAT":
			// PNG spec requires IDAT chunks to be contiguous; reject empty,
			// non-contiguous, or oversized IDAT streams.
			if finishedIDAT || chunkLen == 0 {
				return false
			}
			if uint64(len(idatBuf))+chunkLen > promptInlineImageMaxDecodedBytes {
				return false
			}
			inIDAT = true
			sawIDAT = true
			idatBuf = append(idatBuf, raw[dataStart:dataStart+int(chunkLen)]...)
		case "PLTE":
			if chunkLen == 0 || chunkLen > 768 || chunkLen%3 != 0 {
				return false
			}
		case "IEND":
			if !sawIDAT || len(idatBuf) == 0 || chunkLen != 0 || nextPos != len(raw) {
				return false
			}
			return verifyPNGIDATZlibConsumed(idatBuf, ihdrW, ihdrH)
		case "eXIf":
			if !validateTIFFExifBytes(raw[dataStart : dataStart+int(chunkLen)]) {
				return false
			}
			metaBytes += int(chunkLen)
			if metaBytes > promptInlineImageMaxMetadataBytes {
				return false
			}
		case "sRGB":
			if chunkLen != 1 || raw[dataStart] > 3 {
				return false
			}
			metaBytes += int(chunkLen)
		case "gAMA":
			if chunkLen != 4 {
				return false
			}
			metaBytes += int(chunkLen)
		case "cHRM":
			if chunkLen != 32 {
				return false
			}
			metaBytes += int(chunkLen)
		case "pHYs":
			if chunkLen != 9 || raw[dataStart+8] > 1 {
				return false
			}
			metaBytes += int(chunkLen)
		case "sBIT":
			if chunkLen < 1 || chunkLen > 4 {
				return false
			}
			metaBytes += int(chunkLen)
		case "bKGD":
			if chunkLen != 1 && chunkLen != 2 && chunkLen != 6 {
				return false
			}
			metaBytes += int(chunkLen)
		case "tIME":
			if chunkLen != 7 {
				return false
			}
			metaBytes += int(chunkLen)
		case "tRNS":
			validTRNS := false
			switch ihdrColorType {
			case 0: // grayscale
				validTRNS = chunkLen == 2
			case 2: // truecolor
				validTRNS = chunkLen == 6
			case 3: // indexed palette
				validTRNS = chunkLen >= 1 && chunkLen <= 256
			}
			if !validTRNS {
				return false
			}
			metaBytes += int(chunkLen)
		case "cICP":
			if chunkLen != 4 {
				return false
			}
			metaBytes += int(chunkLen)
		case "mDCv":
			if chunkLen != 24 {
				return false
			}
			metaBytes += int(chunkLen)
		case "cLLI":
			if chunkLen != 8 {
				return false
			}
			metaBytes += int(chunkLen)
		default:
			// Reject iCCP, tEXt/zTXt/iTXt, hIST, sPLT, and unknown/private
			// chunks so unchecked or text-smuggling payloads stay in audit.
			return false
		}
		if metaBytes > promptInlineImageMaxMetadataBytes {
			return false
		}

		pos = nextPos
		chunkIdx++
	}
	return false
}

// verifyPNGIDATZlibConsumed ensures the concatenated IDAT stream contains one
// valid, bounded zlib stream with zero trailing bytes left unread after EOF.
func verifyPNGIDATZlibConsumed(idat []byte, width, height int) bool {
	// Upper bound for 8-bit RGBA scanlines (plus Adam7 interlace filter-byte headroom).
	maxInflated := int64(height)*(int64(width)*4+1) + int64(height)*4 + 64
	if capBytes := int64(promptInlineImageMaxPixels)*4 + 65536; maxInflated > capBytes {
		maxInflated = capBytes
	}
	// bytes.Reader implements io.ByteReader so compress/flate does not wrap it
	// in an internal buffered reader that could over-read trailing garbage.
	br := bytes.NewReader(idat)
	zr, err := zlib.NewReader(br)
	if err != nil {
		return false
	}
	n, copyErr := io.Copy(io.Discard, io.LimitReader(zr, maxInflated+1))
	closeErr := zr.Close()
	if copyErr != nil || closeErr != nil || n > maxInflated {
		return false
	}
	return br.Len() == 0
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
	case 0xe0: // APP0 (strict 14-byte JFIF header without embedded thumbnail)
		return len(payload) == 14 &&
			bytes.Equal(payload[:5], []byte("JFIF\x00")) &&
			payload[7] <= 2 &&
			payload[12] == 0 &&
			payload[13] == 0
	case 0xe1: // APP1 (strict binary Exif TIFF/IFD only; reject XMP XML and smuggled text)
		if !bytes.HasPrefix(payload, []byte("Exif\x00\x00")) {
			return false
		}
		return validateTIFFExifBytes(payload[6:])
	case 0xee: // APP14 (strict 12-byte Adobe color transform)
		return len(payload) == 12 &&
			bytes.Equal(payload[:5], []byte("Adobe")) &&
			payload[11] <= 2
	default:
		// Reject APP2 (ICC_PROFILE) and all other APPn segments fail-closed.
		return false
	}
}

// validateTIFFExifBytes strictly parses an Exif TIFF/IFD structure so an
// attacker cannot smuggle arbitrary text behind an "Exif\x00\x00" header,
// inside free-text Exif tags (UserComment/ImageDescription/MakerNote/XP*),
// or in unreferenced trailing bytes.
func validateTIFFExifBytes(tiff []byte) bool {
	if len(tiff) < 8 || len(tiff) > promptInlineImageMaxMetadataBytes {
		return false
	}
	var bo binary.ByteOrder
	switch {
	case tiff[0] == 'I' && tiff[1] == 'I':
		bo = binary.LittleEndian
	case tiff[0] == 'M' && tiff[1] == 'M':
		bo = binary.BigEndian
	default:
		return false
	}
	if bo.Uint16(tiff[2:4]) != 42 {
		return false
	}
	ifd0 := bo.Uint32(tiff[4:8])
	if ifd0 < 8 || uint64(ifd0)+2 > uint64(len(tiff)) {
		return false
	}

	covered := make([]bool, len(tiff))
	markRange := func(start, length int) bool {
		if start < 0 || length < 0 || start+length > len(tiff) {
			return false
		}
		for i := start; i < start+length; i++ {
			covered[i] = true
		}
		return true
	}
	if !markRange(0, 8) {
		return false
	}

	type exifIFDWork struct {
		offset uint32
		isExif bool
	}

	queue := []exifIFDWork{{offset: ifd0, isExif: false}}
	visited := make(map[uint32]struct{}, 4)
	ifdCount := 0
	totalEntries := 0

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		off := cur.offset
		if _, seen := visited[off]; seen {
			return false
		}
		visited[off] = struct{}{}
		ifdCount++
		if ifdCount > promptInlineImageMaxExifIFDs {
			return false
		}
		if off < 8 || uint64(off)+2 > uint64(len(tiff)) {
			return false
		}
		entryCount := int(bo.Uint16(tiff[off : off+2]))
		totalEntries += entryCount
		if totalEntries > promptInlineImageMaxExifEntries {
			return false
		}
		tableEnd := uint64(off) + 2 + uint64(entryCount)*12 + 4
		if tableEnd > uint64(len(tiff)) {
			return false
		}
		if !markRange(int(off), int(tableEnd-uint64(off))) {
			return false
		}

		for i := 0; i < entryCount; i++ {
			entryPos := int(off) + 2 + i*12
			tag := bo.Uint16(tiff[entryPos : entryPos+2])
			typ := bo.Uint16(tiff[entryPos+2 : entryPos+4])
			count := bo.Uint32(tiff[entryPos+4 : entryPos+8])
			rawVal := tiff[entryPos+8 : entryPos+12]

			subIFDOff, ok := validateAllowlistedExifEntry(tiff, bo, cur.isExif, tag, typ, count, rawVal, markRange)
			if !ok {
				return false
			}
			if subIFDOff != 0 {
				queue = append(queue, exifIFDWork{offset: subIFDOff, isExif: true})
			}
		}

		nextOffPos := int(off) + 2 + entryCount*12
		nextIFD := bo.Uint32(tiff[nextOffPos : nextOffPos+4])
		if nextIFD != 0 {
			if cur.isExif {
				return false
			}
			queue = append(queue, exifIFDWork{offset: nextIFD, isExif: false})
		}
	}

	// Reject any non-zero unreferenced bytes (e.g. trailing smuggled text)
	// and bound zero alignment padding.
	uncovered := 0
	for i, used := range covered {
		if used {
			continue
		}
		if tiff[i] != 0 {
			return false
		}
		uncovered++
		if uncovered > promptInlineImageMaxExifZeroGapBytes {
			return false
		}
	}
	return true
}

// validateAllowlistedExifEntry enforces a strict numeric-only Exif tag
// allowlist. Any unknown, free-text, opaque vendor, or thumbnail tag returns
// false so potentially smuggled content stays intact in prompt audit.
func validateAllowlistedExifEntry(
	tiff []byte,
	bo binary.ByteOrder,
	isExifSubIFD bool,
	tag uint16,
	typ uint16,
	count uint32,
	rawVal []byte,
	markRange func(start, length int) bool,
) (subIFDOff uint32, ok bool) {
	readInlineShort := func() (uint16, bool) {
		if typ != 3 || count != 1 || rawVal[2] != 0 || rawVal[3] != 0 {
			return 0, false
		}
		return bo.Uint16(rawVal[0:2]), true
	}
	readPositiveRational := func() bool {
		if typ != 5 || count != 1 {
			return false
		}
		valOff := bo.Uint32(rawVal)
		if valOff < 8 || uint64(valOff)+8 > uint64(len(tiff)) {
			return false
		}
		if !markRange(int(valOff), 8) {
			return false
		}
		denom := bo.Uint32(tiff[valOff+4 : valOff+8])
		return denom > 0
	}
	readDimension := func() bool {
		if count != 1 {
			return false
		}
		var dim uint32
		switch typ {
		case 3: // SHORT
			if rawVal[2] != 0 || rawVal[3] != 0 {
				return false
			}
			dim = uint32(bo.Uint16(rawVal[0:2]))
		case 4: // LONG
			dim = bo.Uint32(rawVal)
		default:
			return false
		}
		return dim >= 1 && dim <= promptInlineImageMaxDimension
	}

	if !isExifSubIFD {
		switch tag {
		case 0x0112: // Orientation (1..8)
			v, valid := readInlineShort()
			return 0, valid && v >= 1 && v <= 8
		case 0x011a, 0x011b: // XResolution, YResolution (RATIONAL=1)
			return 0, readPositiveRational()
		case 0x0128: // ResolutionUnit (1..3)
			v, valid := readInlineShort()
			return 0, valid && v >= 1 && v <= 3
		case 0x0213: // YCbCrPositioning (1..2)
			v, valid := readInlineShort()
			return 0, valid && v >= 1 && v <= 2
		case 0x8769: // ExifIFDPointer (LONG=1 -> allowlisted sub-IFD)
			if typ != 4 || count != 1 {
				return 0, false
			}
			off := bo.Uint32(rawVal)
			if off < 8 || uint64(off)+2 > uint64(len(tiff)) {
				return 0, false
			}
			return off, true
		default:
			return 0, false
		}
	}

	// Strictly allowlisted numeric-only tags inside Exif sub-IFD.
	switch tag {
	case 0x9000, 0xa000: // ExifVersion, FlashpixVersion (4 ASCII digits)
		if typ != 7 || count != 4 {
			return 0, false
		}
		for _, b := range rawVal {
			if b < '0' || b > '9' {
				return 0, false
			}
		}
		return 0, true
	case 0x9101: // ComponentsConfiguration (4 component codes 0..6)
		if typ != 7 || count != 4 {
			return 0, false
		}
		for _, b := range rawVal {
			if b > 6 {
				return 0, false
			}
		}
		return 0, true
	case 0xa001: // ColorSpace (1=sRGB, 0xffff=Uncalibrated)
		v, valid := readInlineShort()
		return 0, valid && (v == 1 || v == 0xffff)
	case 0xa002, 0xa003: // PixelXDimension, PixelYDimension
		return 0, readDimension()
	default:
		return 0, false
	}
}

func validateInlineGIFContainer(raw []byte) (int64, bool) {
	if len(raw) < 14 || (!bytes.HasPrefix(raw, []byte("GIF87a")) && !bytes.HasPrefix(raw, []byte("GIF89a"))) {
		return 0, false
	}
	lsdW := int(binary.LittleEndian.Uint16(raw[6:8]))
	lsdH := int(binary.LittleEndian.Uint16(raw[8:10]))
	if lsdW <= 0 || lsdH <= 0 ||
		lsdW > promptInlineImageMaxDimension || lsdH > promptInlineImageMaxDimension ||
		int64(lsdW)*int64(lsdH) > promptInlineImageMaxPixels {
		return 0, false
	}
	pos := 13
	if raw[10]&0x80 != 0 {
		pos += 3 * (1 << ((raw[10] & 0x07) + 1))
	}
	if pos >= len(raw) {
		return 0, false
	}

	frames := 0
	var totalFramePixels int64
	for pos < len(raw) {
		b := raw[pos]
		pos++
		switch b {
		case 0x3b: // GIF trailer
			return totalFramePixels, frames > 0 && pos == len(raw)
		case 0x2c: // Image descriptor
			if len(raw)-pos < 9 {
				return 0, false
			}
			frameW := int(binary.LittleEndian.Uint16(raw[pos+4 : pos+6]))
			frameH := int(binary.LittleEndian.Uint16(raw[pos+6 : pos+8]))
			packed := raw[pos+8]
			pos += 9
			if frameW <= 0 || frameH <= 0 ||
				frameW > promptInlineImageMaxDimension || frameH > promptInlineImageMaxDimension {
				return 0, false
			}
			frames++
			if frames > promptInlineImageMaxGIFFrames {
				return 0, false
			}
			totalFramePixels += int64(frameW) * int64(frameH)
			if totalFramePixels > int64(promptInlineImageMaxPixels)*4 {
				return 0, false
			}
			if packed&0x80 != 0 {
				pos += 3 * (1 << ((packed & 0x07) + 1))
			}
			if pos >= len(raw) {
				return 0, false
			}
			pos++ // LZW minimum code size
			nextPos, _, ok := skipGIFSubBlocks(raw, pos)
			if !ok {
				return 0, false
			}
			pos = nextPos
		case 0x21: // Extension introducer
			if pos >= len(raw) {
				return 0, false
			}
			label := raw[pos]
			pos++
			switch label {
			case 0xf9: // Graphic Control Extension
				nextPos, nBytes, ok := skipGIFSubBlocks(raw, pos)
				if !ok || nBytes > 16 {
					return 0, false
				}
				pos = nextPos
			case 0xff: // Application Extension (allow only exact 5-byte NETSCAPE2.0/ANIMEXTS1.0 loop control)
				if len(raw)-pos < 17 || raw[pos] != 11 {
					return 0, false
				}
				appID := raw[pos+1 : pos+12]
				if !bytes.Equal(appID, []byte("NETSCAPE2.0")) && !bytes.Equal(appID, []byte("ANIMEXTS1.0")) {
					return 0, false
				}
				// Require exact single 3-byte loop sub-block + immediate 0x00 terminator:
				// [0x03, 0x01, loopLo, loopHi, 0x00]. Any extra sub-block is rejected.
				if raw[pos+12] != 0x03 || raw[pos+13] != 0x01 || raw[pos+16] != 0x00 {
					return 0, false
				}
				pos += 17
			default:
				// Reject Comment (0xfe), Plain Text (0x01), and unknown extensions.
				return 0, false
			}
		default:
			return 0, false
		}
	}
	return 0, false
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

func validateInlineWebPContainer(raw []byte) (int, int, bool) {
	if len(raw) < 20 || !bytes.Equal(raw[:4], []byte("RIFF")) || !bytes.Equal(raw[8:12], []byte("WEBP")) {
		return 0, 0, false
	}
	riffSize := uint64(binary.LittleEndian.Uint32(raw[4:8]))
	if riffSize != uint64(len(raw)-8) {
		return 0, 0, false
	}
	pos := 12
	imageChunks := 0
	imageFourCC := ""
	vp8xChunks := 0
	vp8xHasAlpha := false
	vp8xWidth := 0
	vp8xHeight := 0
	alphChunks := 0
	metaBytes := 0
	for pos < len(raw) {
		if len(raw)-pos < 8 {
			return 0, 0, false
		}
		fourCC := string(raw[pos : pos+4])
		chunkSize := uint64(binary.LittleEndian.Uint32(raw[pos+4 : pos+8]))
		paddedSize := chunkSize + (chunkSize & 1)
		if paddedSize > uint64(len(raw)-pos-8) {
			return 0, 0, false
		}
		if chunkSize&1 == 1 && raw[pos+8+int(chunkSize)] != 0 {
			return 0, 0, false
		}
		switch fourCC {
		case "VP8 ":
			// Require exactly one encoded image chunk so attackers cannot
			// append a second un-decoded VP8/VP8L chunk carrying hidden data.
			imageChunks++
			if imageChunks > 1 {
				return 0, 0, false
			}
			imageFourCC = fourCC
		case "VP8L":
			// Lossless VP8L carries alpha natively and MUST NOT coexist with an
			// ALPH chunk (RFC 9649).
			if alphChunks > 0 {
				return 0, 0, false
			}
			imageChunks++
			if imageChunks > 1 {
				return 0, 0, false
			}
			imageFourCC = fourCC
		case "VP8X":
			// Extended format header must appear first and be exactly 10 bytes.
			if pos != 12 || vp8xChunks > 0 || chunkSize != 10 {
				return 0, 0, false
			}
			vp8x := raw[pos+8 : pos+18]
			// RFC 9649 Section 2.7: reserved bits (7, 6, 0) and reserved bytes
			// [1..3] must all be zero so no hidden bytes can be smuggled.
			if vp8x[0]&0xC1 != 0 || vp8x[1] != 0 || vp8x[2] != 0 || vp8x[3] != 0 {
				return 0, 0, false
			}
			w := (int(vp8x[4]) | int(vp8x[5])<<8 | int(vp8x[6])<<16) + 1
			h := (int(vp8x[7]) | int(vp8x[8])<<8 | int(vp8x[9])<<16) + 1
			if w <= 0 || h <= 0 ||
				w > promptInlineImageMaxDimension || h > promptInlineImageMaxDimension ||
				int64(w)*int64(h) > promptInlineImageMaxPixels {
				return 0, 0, false
			}
			vp8xChunks++
			vp8xHasAlpha = vp8x[0]&0x10 != 0
			vp8xWidth = w
			vp8xHeight = h
		case "ALPH":
			// ALPH is only valid in extended format when VP8X declares alpha,
			// and MUST precede the lossy VP8 bitstream (never after VP8/VP8L).
			if vp8xChunks == 0 || !vp8xHasAlpha || imageChunks > 0 || alphChunks > 0 || chunkSize < 1 {
				return 0, 0, false
			}
			alph := raw[pos+8 : pos+8+int(chunkSize)]
			// RFC 9649 Section 2.7.1.3: reserved bits 7..6 must be 0.
			if alph[0]&0xC0 != 0 {
				return 0, 0, false
			}
			compression := alph[0] & 0x03
			// Only uncompressed alpha (compression == 0) has an exact,
			// verifiable byte length (1 + canvasWidth*canvasHeight). Compressed
			// ALPH bitstreams (compression != 0) fail closed so unread trailing
			// payload bytes cannot be smuggled past prompt audit.
			if compression != 0 {
				return 0, 0, false
			}
			expectedLen := 1 + uint64(vp8xWidth)*uint64(vp8xHeight)
			if uint64(len(alph)) != expectedLen {
				return 0, 0, false
			}
			alphChunks++
		case "EXIF":
			if !validateTIFFExifBytes(raw[pos+8 : pos+8+int(chunkSize)]) {
				return 0, 0, false
			}
			metaBytes += int(chunkSize)
			if metaBytes > promptInlineImageMaxMetadataBytes {
				return 0, 0, false
			}
		default:
			// Reject ICCP, XMP, and unknown chunks.
			return 0, 0, false
		}
		pos += 8 + int(paddedSize)
	}
	if alphChunks > 0 && imageFourCC != "VP8 " {
		return 0, 0, false
	}
	if imageChunks != 1 || pos != len(raw) {
		return 0, 0, false
	}
	return vp8xWidth, vp8xHeight, true
}
