package openaivideo

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
)

const (
	// MaxMoovBytes caps the MP4 moov box size to 4 MiB to defend against
	// metadata memory amplification and box-parsing DoS.
	MaxMoovBytes int64 = 4 << 20
	// MaxBoxNestDepth caps recursive container box traversal inside moov.
	MaxBoxNestDepth = 16
	// DefaultMaxMP4Bytes is the default maximum staged MP4 size (32 MiB).
	DefaultMaxMP4Bytes int64 = 32 << 20

	maxFtypBytes     int64 = 4 << 10
	maxTopLevelBoxes       = 1024
	maxMoovBoxes           = 8192
	maxDrefEntries         = 1024
)

// ErrInvalidMP4 indicates that an uploaded payload failed strict ISO BMFF MP4
// structural or security validation.
var ErrInvalidMP4 = errors.New("invalid MP4 video file")

// MP4ValidationInfo summarizes the validated ISO BMFF structure.
type MP4ValidationInfo struct {
	MajorBrand  string
	TotalBytes  int64
	MoovBytes   int64
	MdatCount   int
	MdatBytes   int64
	VideoTracks int
}

// allowedMP4Brands lists safe ISO BMFF MP4 / 3GP / fMP4 brands.
var allowedMP4Brands = map[string]struct{}{
	"isom": {},
	"iso2": {},
	"iso3": {},
	"iso4": {},
	"iso5": {},
	"iso6": {},
	"iso7": {},
	"iso8": {},
	"iso9": {},
	"mp41": {},
	"mp42": {},
	"mp71": {},
	"avc1": {},
	"av01": {},
	"hvc1": {},
	"hev1": {},
	"mp4v": {},
	"M4V ": {},
	"M4VH": {},
	"M4VP": {},
	"dash": {},
	"msdh": {},
	"msix": {},
	"cmfc": {},
	"cmf2": {},
	"piff": {},
	"3gp4": {},
	"3gp5": {},
	"3gp6": {},
	"3gp7": {},
	"3gp8": {},
	"3gp9": {},
	"3g2a": {},
	"3g2b": {},
	"3g2c": {},
	"f4v ": {},
}

// forbiddenMoovBoxTypes are box types rejected anywhere inside moov because
// they can trigger decompression bombs (cmov/dcom/cmvd) or external resource /
// file references (rmra/rmda/rdrf/alis/rsrc).
var forbiddenMoovBoxTypes = map[string]string{
	"cmov": "compressed moov (cmov) is not allowed",
	"dcom": "compressed moov (dcom) is not allowed",
	"cmvd": "compressed moov (cmvd) is not allowed",
	"rmra": "reference movie atom (rmra) is not allowed",
	"rmda": "reference movie atom (rmda) is not allowed",
	"rdrf": "external data reference (rdrf) is not allowed",
	"alis": "external alias reference (alis) is not allowed",
	"rsrc": "external resource reference (rsrc) is not allowed",
}

// moovContainerBoxes lists ISO BMFF container boxes traversed recursively
// inside moov to enforce depth bounds, detect vide tracks, and inspect all
// dref / forbidden atoms.
var moovContainerBoxes = map[string]bool{
	"moov": true,
	"trak": true,
	"edts": true,
	"mdia": true,
	"minf": true,
	"dinf": true,
	"stbl": true,
	"mvex": true,
	"udta": true,
	"sinf": true,
	"schi": true,
	"tref": true,
	"gmhd": true,
	"clip": true,
	"matt": true,
	"ilst": true,
	"strk": true,
	"strd": true,
}

type boxHeader struct {
	boxType     string
	headerLen   int64
	payloadSize int64 // -1 when openEnded (size == 0)
	openEnded   bool
}

func readStreamBoxHeader(r io.Reader) (boxHeader, bool, error) {
	var hdr [8]byte
	n, err := io.ReadFull(r, hdr[:])
	if err == io.EOF && n == 0 {
		return boxHeader{}, true, nil
	}
	if err != nil {
		return boxHeader{}, false, fmt.Errorf("%w: truncated box header", ErrInvalidMP4)
	}

	size32 := binary.BigEndian.Uint32(hdr[0:4])
	boxType := string(hdr[4:8])

	switch size32 {
	case 0:
		return boxHeader{
			boxType:     boxType,
			headerLen:   8,
			payloadSize: -1,
			openEnded:   true,
		}, false, nil
	case 1:
		var ext [8]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return boxHeader{}, false, fmt.Errorf("%w: truncated extended box size", ErrInvalidMP4)
		}
		size64 := binary.BigEndian.Uint64(ext[:])
		if size64 < 16 || size64 > math.MaxInt64 {
			return boxHeader{}, false, fmt.Errorf("%w: invalid 64-bit box size", ErrInvalidMP4)
		}
		return boxHeader{
			boxType:     boxType,
			headerLen:   16,
			payloadSize: int64(size64) - 16,
		}, false, nil
	default:
		if size32 < 8 {
			return boxHeader{}, false, fmt.Errorf("%w: invalid box size %d", ErrInvalidMP4, size32)
		}
		return boxHeader{
			boxType:     boxType,
			headerLen:   8,
			payloadSize: int64(size32) - 8,
		}, false, nil
	}
}

// ValidateMP4 performs a single-pass, O(1)-RAM (bounded by MaxMoovBytes)
// pure-Go ISO BMFF MP4 structural and security validation:
//   - Leading ftyp box with whitelisted MP4 brand (rejects text/M3U8/non-MP4 disguises)
//   - Unique moov box with size <= MaxMoovBytes (4 MiB)
//   - At least one non-empty mdat box (supports both faststart and non-faststart layouts)
//   - At least one video track (trak/mdia/hdlr with handler_type == "vide")
//   - Rejects cmov/dcom/cmvd (zlib moov bombs) and reference atoms (rmra/rmda/rdrf/alis/rsrc)
//   - Recursively validates every moov/**/dref (max nesting depth 16): only self-contained
//     "url " entries (flags & 0x01 != 0 with no external URI payload) are allowed.
func ValidateMP4(r io.Reader, maxBytes int64) (*MP4ValidationInfo, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: empty input", ErrInvalidMP4)
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxMP4Bytes
	}

	// Read at most maxBytes+1 so oversized inputs fail deterministically without
	// draining unbounded streams.
	lr := io.LimitReader(r, maxBytes+1)

	var (
		info      MP4ValidationInfo
		boxCount  int
		sawFtyp   bool
		moovCount int
		metaBytes int64
	)

	for {
		bh, eof, err := readStreamBoxHeader(lr)
		if err != nil {
			return nil, err
		}
		if eof {
			break
		}

		boxCount++
		if boxCount > maxTopLevelBoxes {
			return nil, fmt.Errorf("%w: too many top-level boxes", ErrInvalidMP4)
		}

		if boxCount == 1 && bh.boxType != "ftyp" {
			return nil, fmt.Errorf("%w: missing leading ftyp box", ErrInvalidMP4)
		}

		if bh.headerLen > maxBytes-info.TotalBytes {
			return nil, fmt.Errorf("%w: file exceeds maximum allowed size of %d bytes", ErrInvalidMP4, maxBytes)
		}
		info.TotalBytes += bh.headerLen

		if reason, forbidden := forbiddenMoovBoxTypes[bh.boxType]; forbidden {
			return nil, fmt.Errorf("%w: %s", ErrInvalidMP4, reason)
		}

		readBoundedMetadata := func(boxName string) ([]byte, int64, error) {
			if bh.headerLen > MaxMoovBytes-metaBytes {
				return nil, 0, fmt.Errorf("%w: %s box exceeds %d byte metadata limit", ErrInvalidMP4, boxName, MaxMoovBytes)
			}
			remMeta := MaxMoovBytes - metaBytes - bh.headerLen
			remFile := maxBytes - info.TotalBytes
			if bh.openEnded {
				maxPayload := remMeta
				if remFile < maxPayload {
					maxPayload = remFile
				}
				if maxPayload < 0 {
					return nil, 0, fmt.Errorf("%w: %s box exceeds size limit", ErrInvalidMP4, boxName)
				}
				data, readErr := io.ReadAll(io.LimitReader(lr, maxPayload+1))
				if readErr != nil {
					return nil, 0, fmt.Errorf("%w: failed to read %s box", ErrInvalidMP4, boxName)
				}
				if int64(len(data)) > maxPayload {
					return nil, 0, fmt.Errorf("%w: %s box exceeds %d byte limit", ErrInvalidMP4, boxName, MaxMoovBytes)
				}
				info.TotalBytes += int64(len(data))
				boxTotal := bh.headerLen + int64(len(data))
				metaBytes += boxTotal
				return data, boxTotal, nil
			}
			if bh.payloadSize > remMeta {
				return nil, 0, fmt.Errorf("%w: %s box exceeds %d byte limit", ErrInvalidMP4, boxName, MaxMoovBytes)
			}
			if bh.payloadSize > remFile {
				return nil, 0, fmt.Errorf("%w: %s box exceeds file size limit", ErrInvalidMP4, boxName)
			}
			buf := make([]byte, bh.payloadSize)
			if _, readErr := io.ReadFull(lr, buf); readErr != nil {
				return nil, 0, fmt.Errorf("%w: truncated %s box", ErrInvalidMP4, boxName)
			}
			info.TotalBytes += bh.payloadSize
			boxTotal := bh.headerLen + bh.payloadSize
			metaBytes += boxTotal
			return buf, boxTotal, nil
		}

		switch bh.boxType {
		case "ftyp":
			if sawFtyp {
				return nil, fmt.Errorf("%w: duplicate ftyp box", ErrInvalidMP4)
			}
			if bh.openEnded || bh.payloadSize < 8 || bh.payloadSize > maxFtypBytes || (bh.payloadSize-8)%4 != 0 {
				return nil, fmt.Errorf("%w: malformed ftyp box", ErrInvalidMP4)
			}
			if bh.payloadSize > maxBytes-info.TotalBytes {
				return nil, fmt.Errorf("%w: ftyp box exceeds file size limit", ErrInvalidMP4)
			}
			buf := make([]byte, bh.payloadSize)
			if _, err := io.ReadFull(lr, buf); err != nil {
				return nil, fmt.Errorf("%w: truncated ftyp box", ErrInvalidMP4)
			}
			info.TotalBytes += bh.payloadSize
			majorBrand, err := validateFtypBrands(buf)
			if err != nil {
				return nil, err
			}
			sawFtyp = true
			info.MajorBrand = majorBrand

		case "moov":
			moovCount++
			if moovCount > 1 {
				return nil, fmt.Errorf("%w: duplicate moov box", ErrInvalidMP4)
			}
			moovPayload, totalMoov, err := readBoundedMetadata("moov")
			if err != nil {
				return nil, err
			}
			info.MoovBytes = totalMoov

			videoTracks, err := validateMoovPayload(moovPayload)
			if err != nil {
				return nil, err
			}
			info.VideoTracks = videoTracks

			if bh.openEnded {
				goto done
			}

		case "meta":
			metaPayload, _, err := readBoundedMetadata("meta")
			if err != nil {
				return nil, err
			}
			if err := validateMetaBox(metaPayload, 1, &moovScanState{}); err != nil {
				return nil, err
			}
			if bh.openEnded {
				goto done
			}

		case "udta":
			udtaPayload, _, err := readBoundedMetadata("udta")
			if err != nil {
				return nil, err
			}
			if err := scanMoovContainer(udtaPayload, 1, false, false, &moovScanState{}); err != nil {
				return nil, err
			}
			if bh.openEnded {
				goto done
			}

		case "dinf", "dref":
			return nil, fmt.Errorf("%w: top-level %q box is not allowed", ErrInvalidMP4, bh.boxType)

		case "mdat":
			info.MdatCount++
			if bh.openEnded {
				n, copyErr := io.Copy(io.Discard, lr)
				if copyErr != nil {
					return nil, fmt.Errorf("%w: failed to read mdat box", ErrInvalidMP4)
				}
				if n > maxBytes-info.TotalBytes {
					return nil, fmt.Errorf("%w: file exceeds maximum allowed size of %d bytes", ErrInvalidMP4, maxBytes)
				}
				info.TotalBytes += n
				info.MdatBytes += n
				goto done
			}
			if bh.payloadSize > maxBytes-info.TotalBytes {
				return nil, fmt.Errorf("%w: mdat box exceeds file size limit", ErrInvalidMP4)
			}
			if _, copyErr := io.CopyN(io.Discard, lr, bh.payloadSize); copyErr != nil {
				return nil, fmt.Errorf("%w: truncated mdat box", ErrInvalidMP4)
			}
			info.TotalBytes += bh.payloadSize
			info.MdatBytes += bh.payloadSize

		default:
			if bh.openEnded {
				n, copyErr := io.Copy(io.Discard, lr)
				if copyErr != nil {
					return nil, fmt.Errorf("%w: failed to read %q box", ErrInvalidMP4, bh.boxType)
				}
				if n > maxBytes-info.TotalBytes {
					return nil, fmt.Errorf("%w: file exceeds maximum allowed size of %d bytes", ErrInvalidMP4, maxBytes)
				}
				info.TotalBytes += n
				goto done
			}
			if bh.payloadSize > maxBytes-info.TotalBytes {
				return nil, fmt.Errorf("%w: box %q exceeds file size limit", ErrInvalidMP4, bh.boxType)
			}
			if _, copyErr := io.CopyN(io.Discard, lr, bh.payloadSize); copyErr != nil {
				return nil, fmt.Errorf("%w: truncated %q box", ErrInvalidMP4, bh.boxType)
			}
			info.TotalBytes += bh.payloadSize
		}
	}

done:
	if info.TotalBytes > maxBytes {
		return nil, fmt.Errorf("%w: file exceeds maximum allowed size of %d bytes", ErrInvalidMP4, maxBytes)
	}
	if !sawFtyp {
		return nil, fmt.Errorf("%w: missing ftyp box", ErrInvalidMP4)
	}
	if moovCount != 1 {
		return nil, fmt.Errorf("%w: missing moov box", ErrInvalidMP4)
	}
	if info.MdatCount == 0 || info.MdatBytes <= 0 {
		return nil, fmt.Errorf("%w: missing non-empty mdat box", ErrInvalidMP4)
	}
	if info.VideoTracks == 0 {
		return nil, fmt.Errorf("%w: missing video (vide) track", ErrInvalidMP4)
	}
	return &info, nil
}

func validateFtypBrands(payload []byte) (string, error) {
	major := string(payload[0:4])
	if _, ok := allowedMP4Brands[major]; ok {
		return major, nil
	}
	for off := 8; off+4 <= len(payload); off += 4 {
		brand := string(payload[off : off+4])
		if _, ok := allowedMP4Brands[brand]; ok {
			return major, nil
		}
	}
	return "", fmt.Errorf("%w: unsupported ftyp brand %q", ErrInvalidMP4, major)
}

type moovScanState struct {
	boxCount    int
	videoTracks int
}

func validateMoovPayload(moovPayload []byte) (int, error) {
	state := &moovScanState{}
	// moov itself is depth 1; its immediate children are depth 2.
	if err := scanMoovContainer(moovPayload, 1, false, false, state); err != nil {
		return 0, err
	}
	return state.videoTracks, nil
}

func parseSliceBoxHeader(data []byte) (boxType string, headerLen int, payloadLen int, err error) {
	if len(data) < 8 {
		return "", 0, 0, fmt.Errorf("%w: truncated child box header", ErrInvalidMP4)
	}
	size32 := binary.BigEndian.Uint32(data[0:4])
	boxType = string(data[4:8])
	switch size32 {
	case 0:
		return boxType, 8, len(data) - 8, nil
	case 1:
		if len(data) < 16 {
			return "", 0, 0, fmt.Errorf("%w: truncated extended child box header", ErrInvalidMP4)
		}
		size64 := binary.BigEndian.Uint64(data[8:16])
		if size64 < 16 || size64 > uint64(len(data)) {
			return "", 0, 0, fmt.Errorf("%w: invalid extended child box size", ErrInvalidMP4)
		}
		return boxType, 16, int(size64) - 16, nil
	default:
		if size32 < 8 || uint64(size32) > uint64(len(data)) {
			return "", 0, 0, fmt.Errorf("%w: child box %q exceeds parent bounds", ErrInvalidMP4, boxType)
		}
		return boxType, 8, int(size32) - 8, nil
	}
}

func scanMoovContainer(data []byte, depth int, inTrak bool, inMdia bool, state *moovScanState) error {
	if depth > MaxBoxNestDepth {
		return fmt.Errorf("%w: box nesting depth exceeds %d", ErrInvalidMP4, MaxBoxNestDepth)
	}
	offset := 0
	for offset < len(data) {
		boxType, hdrLen, payloadLen, err := parseSliceBoxHeader(data[offset:])
		if err != nil {
			return err
		}
		state.boxCount++
		if state.boxCount > maxMoovBoxes {
			return fmt.Errorf("%w: too many boxes inside moov", ErrInvalidMP4)
		}
		payload := data[offset+hdrLen : offset+hdrLen+payloadLen]
		offset += hdrLen + payloadLen

		if reason, forbidden := forbiddenMoovBoxTypes[boxType]; forbidden {
			return fmt.Errorf("%w: %s", ErrInvalidMP4, reason)
		}

		switch boxType {
		case "dref":
			if depth+1 > MaxBoxNestDepth {
				return fmt.Errorf("%w: box nesting depth exceeds %d", ErrInvalidMP4, MaxBoxNestDepth)
			}
			if err := validateDrefBox(payload); err != nil {
				return err
			}
		case "hdlr":
			if inTrak && inMdia {
				if len(payload) < 12 {
					return fmt.Errorf("%w: truncated hdlr box", ErrInvalidMP4)
				}
				if string(payload[8:12]) == "vide" {
					state.videoTracks++
				}
			}
		case "meta":
			if err := validateMetaBox(payload, depth+1, state); err != nil {
				return err
			}
		default:
			if moovContainerBoxes[boxType] {
				nextInTrak := inTrak || boxType == "trak"
				nextInMdia := inMdia || (nextInTrak && boxType == "mdia")
				if err := scanMoovContainer(payload, depth+1, nextInTrak, nextInMdia, state); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// canSplitCompleteBoxSequence reports whether data partitions cleanly into one
// or more syntactically valid ISO BMFF boxes reaching exact len(data).
func canSplitCompleteBoxSequence(data []byte) bool {
	if len(data) < 8 {
		return false
	}
	offset := 0
	boxes := 0
	for offset < len(data) {
		boxes++
		if boxes > maxMoovBoxes {
			return false
		}
		_, hdrLen, payloadLen, err := parseSliceBoxHeader(data[offset:])
		if err != nil {
			return false
		}
		step := hdrLen + payloadLen
		if step <= 0 || step > len(data)-offset {
			return false
		}
		offset += step
	}
	return offset == len(data) && boxes > 0
}

// validateMetaBox fail-closed validates both ISO BMFF FullBox meta (version 0/1,
// flags 0) and QuickTime raw container meta. When both interpretations cleanly
// split into child box sequences, both paths are scanned so neither parser can
// smuggle forbidden atoms or external dref entries.
func validateMetaBox(payload []byte, depth int, state *moovScanState) error {
	if depth > MaxBoxNestDepth {
		return fmt.Errorf("%w: box nesting depth exceeds %d", ErrInvalidMP4, MaxBoxNestDepth)
	}
	isFullBoxHeader := len(payload) >= 4 && payload[0] <= 1 && payload[1] == 0 && payload[2] == 0 && payload[3] == 0
	if len(payload) == 0 || (len(payload) == 4 && isFullBoxHeader) {
		return nil
	}

	fullBoxValid := isFullBoxHeader && canSplitCompleteBoxSequence(payload[4:])
	// A QuickTime raw container meta always starts with a concrete child box
	// size (non-zero size32); rejecting leading size32==0 prevents a malformed
	// ISO FullBox meta (00 00 00 00 + garbage) from passing as an open-ended
	// unknown box.
	rawValid := len(payload) >= 8 && binary.BigEndian.Uint32(payload[0:4]) != 0 && canSplitCompleteBoxSequence(payload)
	if !fullBoxValid && !rawValid {
		return fmt.Errorf("%w: malformed meta box", ErrInvalidMP4)
	}
	if fullBoxValid {
		if err := scanMoovContainer(payload[4:], depth, false, false, state); err != nil {
			return err
		}
	}
	if rawValid {
		if err := scanMoovContainer(payload, depth, false, false, state); err != nil {
			return err
		}
	}
	return nil
}

// validateDrefBox strictly allows only self-contained "url " entries
// (flags & 0x01 != 0 and no external URI payload). Any "urn ", "alis", "rsrc",
// non-self-contained "url ", or URI payload is rejected to prevent FFmpeg
// SSRF/LFI via external data references.
func validateDrefBox(payload []byte) error {
	if len(payload) < 8 {
		return fmt.Errorf("%w: truncated dref box", ErrInvalidMP4)
	}
	entryCount := binary.BigEndian.Uint32(payload[4:8])
	if entryCount == 0 || entryCount > maxDrefEntries {
		return fmt.Errorf("%w: invalid dref entry_count %d", ErrInvalidMP4, entryCount)
	}
	rest := payload[8:]
	offset := 0
	for i := uint32(0); i < entryCount; i++ {
		if offset >= len(rest) {
			return fmt.Errorf("%w: truncated dref entries", ErrInvalidMP4)
		}
		entryType, hdrLen, entryPayloadLen, err := parseSliceBoxHeader(rest[offset:])
		if err != nil {
			return fmt.Errorf("%w: malformed dref entry: %v", ErrInvalidMP4, err)
		}
		entryPayload := rest[offset+hdrLen : offset+hdrLen+entryPayloadLen]
		offset += hdrLen + entryPayloadLen

		if entryType != "url " {
			return fmt.Errorf("%w: unsupported dref entry type %q (only self-contained \"url \" allowed)", ErrInvalidMP4, entryType)
		}
		if len(entryPayload) < 4 {
			return fmt.Errorf("%w: truncated dref url entry", ErrInvalidMP4)
		}
		flags := uint32(entryPayload[1])<<16 | uint32(entryPayload[2])<<8 | uint32(entryPayload[3])
		if flags&0x01 == 0 {
			return fmt.Errorf("%w: external dref url entry without self-contained flag is not allowed", ErrInvalidMP4)
		}
		// Reject any non-NUL URI bytes even if flags claim self-contained.
		if len(entryPayload) > 5 {
			return fmt.Errorf("%w: dref url entry must not carry external URI data", ErrInvalidMP4)
		}
		for _, b := range entryPayload[4:] {
			if b != 0 {
				return fmt.Errorf("%w: dref url entry must not carry external URI data", ErrInvalidMP4)
			}
		}
	}
	if offset != len(rest) {
		return fmt.Errorf("%w: trailing unparsed bytes in dref box", ErrInvalidMP4)
	}
	return nil
}
