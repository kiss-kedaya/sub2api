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
	promptInlineImageMaxExifStringBytes  = 64
	promptInlineImageMaxExifNumericBytes = 512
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

// inlineBase64PayloadIsImage strictly decodes the whole payload under a hard
// byte bound and verifies that it is a real PNG/JPEG/GIF/WEBP raster image via
// container framing checks, image.DecodeConfig dimension/pixel/bit-depth
// guards, and full pixel decoding. Text-based formats such as SVG, 16-bit
// images, fake magic-framed payloads, trailing polyglot bytes, and text/comment
// chunks are rejected so unverified content stays in prompt audit and forensics.
func inlineBase64PayloadIsImage(payload string) bool {
	return inlineBase64PayloadIsImageWithBudget(payload, nil)
}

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
	var gifFramePixels int64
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
		case "eXIf":
			if !validateTIFFExifBytes(raw[dataStart : dataStart+int(chunkLen)]) {
				return false
			}
			metaBytes += int(chunkLen)
			if metaBytes > promptInlineImageMaxMetadataBytes {
				return false
			}
		case "tRNS", "cHRM", "gAMA", "iCCP", "sBIT", "sRGB", "bKGD", "hIST", "pHYs", "sPLT", "tIME", "cICP", "mDCv", "cLLI":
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
	case 0xe1: // APP1 (strict binary Exif TIFF/IFD only; reject XMP XML and smuggled text)
		if !bytes.HasPrefix(payload, []byte("Exif\x00\x00")) {
			return false
		}
		return validateTIFFExifBytes(payload[6:])
	case 0xe2: // APP2 (ICC color profile)
		return bytes.HasPrefix(payload, []byte("ICC_PROFILE\x00"))
	case 0xee: // APP14 (Adobe color transform)
		return bytes.HasPrefix(payload, []byte("Adobe"))
	default:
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

	queue := []uint32{ifd0}
	visited := make(map[uint32]struct{}, 4)
	ifdCount := 0
	totalEntries := 0

	for len(queue) > 0 {
		off := queue[0]
		queue = queue[1:]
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

			// Reject free-text, comment, opaque vendor note, and unvalidated
			// embedded thumbnail tags that could smuggle hidden payloads.
			if isDisallowedExifTag(tag) {
				return false
			}

			elemSize, ok := tiffTypeElementSize(typ)
			if !ok {
				return false
			}
			byteLen := uint64(count) * uint64(elemSize)
			if typ == 1 || typ == 2 || typ == 7 {
				if byteLen > promptInlineImageMaxExifStringBytes {
					return false
				}
			} else if byteLen > promptInlineImageMaxExifNumericBytes {
				return false
			}

			if byteLen > 4 {
				valOff := bo.Uint32(rawVal)
				if valOff < 8 || uint64(valOff)+byteLen > uint64(len(tiff)) {
					return false
				}
				if !markRange(int(valOff), int(byteLen)) {
					return false
				}
			}

			// Follow standard sub-IFD pointers (ExifIFD, GPSInfo, InteropIFD).
			if tag == 0x8769 || tag == 0x8825 || tag == 0xa005 {
				if typ != 4 || count != 1 {
					return false
				}
				subOff := bo.Uint32(rawVal)
				if subOff == 0 {
					return false
				}
				queue = append(queue, subOff)
			}
		}

		nextOffPos := int(off) + 2 + entryCount*12
		nextIFD := bo.Uint32(tiff[nextOffPos : nextOffPos+4])
		if nextIFD != 0 {
			queue = append(queue, nextIFD)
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

func isDisallowedExifTag(tag uint16) bool {
	switch tag {
	case 0x010d, // DocumentName
		0x010e, // ImageDescription
		0x013b, // Artist
		0x0201, // JPEGInterchangeFormat (embedded thumbnail offset)
		0x0202, // JPEGInterchangeFormatLength
		0x8298, // Copyright
		0x927c, // MakerNote
		0x9286: // UserComment
		return true
	}
	// Windows XP* UTF-16LE free-text tags (XPTitle..XPSubject).
	return tag >= 0x9c9b && tag <= 0x9c9f
}

func tiffTypeElementSize(typ uint16) (int, bool) {
	switch typ {
	case 1, 2, 6, 7: // BYTE, ASCII, SBYTE, UNDEFINED
		return 1, true
	case 3, 8: // SHORT, SSHORT
		return 2, true
	case 4, 9, 11: // LONG, SLONG, FLOAT
		return 4, true
	case 5, 10, 12: // RATIONAL, SRATIONAL, DOUBLE
		return 8, true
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
	metaBytes := 0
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
			case 0xff: // Application Extension (allow only standard animation loop tags)
				if len(raw)-pos < 12 || raw[pos] != 11 {
					return 0, false
				}
				appID := raw[pos+1 : pos+12]
				if !bytes.Equal(appID, []byte("NETSCAPE2.0")) && !bytes.Equal(appID, []byte("ANIMEXTS1.0")) {
					return 0, false
				}
				nextPos, nBytes, ok := skipGIFSubBlocks(raw, pos)
				if !ok {
					return 0, false
				}
				metaBytes += nBytes
				if metaBytes > promptInlineImageMaxMetadataBytes {
					return 0, false
				}
				pos = nextPos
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

func validateInlineWebPContainer(raw []byte) bool {
	if len(raw) < 20 || !bytes.Equal(raw[:4], []byte("RIFF")) || !bytes.Equal(raw[8:12], []byte("WEBP")) {
		return false
	}
	riffSize := uint64(binary.LittleEndian.Uint32(raw[4:8]))
	if riffSize != uint64(len(raw)-8) {
		return false
	}
	pos := 12
	imageChunks := 0
	vp8xChunks := 0
	alphChunks := 0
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
			// Require exactly one encoded image chunk so attackers cannot
			// append a second un-decoded VP8/VP8L chunk carrying hidden data.
			imageChunks++
			if imageChunks > 1 {
				return false
			}
		case "VP8X":
			vp8xChunks++
			if vp8xChunks > 1 {
				return false
			}
		case "ALPH":
			alphChunks++
			if alphChunks > 1 {
				return false
			}
		case "EXIF":
			if !validateTIFFExifBytes(raw[pos+8 : pos+8+int(chunkSize)]) {
				return false
			}
			metaBytes += int(chunkSize)
			if metaBytes > promptInlineImageMaxMetadataBytes {
				return false
			}
		case "ICCP":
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
	return imageChunks == 1 && pos == len(raw)
}
