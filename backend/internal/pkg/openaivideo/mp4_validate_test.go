//go:build unit

package openaivideo

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"

	"github.com/stretchr/testify/require"
)

func buildBox(boxType string, payload []byte) []byte {
	out := make([]byte, 8+len(payload))
	binary.BigEndian.PutUint32(out[0:4], uint32(len(out)))
	copy(out[4:8], boxType)
	copy(out[8:], payload)
	return out
}

func buildFullBox(boxType string, version byte, flags uint32, payload []byte) []byte {
	full := make([]byte, 4+len(payload))
	full[0] = version
	full[1] = byte((flags >> 16) & 0xff)
	full[2] = byte((flags >> 8) & 0xff)
	full[3] = byte(flags & 0xff)
	copy(full[4:], payload)
	return buildBox(boxType, full)
}

func buildFtyp(major string, compat ...string) []byte {
	payload := make([]byte, 8+4*len(compat))
	copy(payload[0:4], major)
	for i, c := range compat {
		copy(payload[8+4*i:12+4*i], c)
	}
	return buildBox("ftyp", payload)
}

func buildHdlr(handlerType string) []byte {
	payload := make([]byte, 12)
	copy(payload[4:8], handlerType) // after version+flags, pre_defined(4) + handler_type(4)
	return buildFullBox("hdlr", 0, 0, payload)
}

func buildDref(entries ...[]byte) []byte {
	var body bytes.Buffer
	var cnt [4]byte
	binary.BigEndian.PutUint32(cnt[:], uint32(len(entries)))
	_, _ = body.Write(cnt[:])
	for _, e := range entries {
		_, _ = body.Write(e)
	}
	return buildFullBox("dref", 0, 0, body.Bytes())
}

func buildSelfContainedURLBox() []byte {
	return buildFullBox("url ", 0, 0x000001, nil)
}

func buildValidMP4(faststart bool, drefBox []byte, extraMoovChild []byte) []byte {
	if drefBox == nil {
		drefBox = buildDref(buildSelfContainedURLBox())
	}
	dinf := buildBox("dinf", drefBox)
	minf := buildBox("minf", dinf)
	mdia := buildBox("mdia", append(buildHdlr("vide"), minf...))
	trak := buildBox("trak", mdia)
	moovChildren := append([]byte{}, trak...)
	if len(extraMoovChild) > 0 {
		moovChildren = append(moovChildren, extraMoovChild...)
	}
	moov := buildBox("moov", moovChildren)
	mdat := buildBox("mdat", []byte("encoded-video-sample-bytes"))
	ftyp := buildFtyp("isom", "iso2", "avc1", "mp41")

	var out bytes.Buffer
	_, _ = out.Write(ftyp)
	if faststart {
		_, _ = out.Write(moov)
		_, _ = out.Write(mdat)
	} else {
		_, _ = out.Write(mdat)
		_, _ = out.Write(moov)
	}
	return out.Bytes()
}

func TestValidateMP4ValidFaststartAndNonFaststart(t *testing.T) {
	for _, tc := range []struct {
		name      string
		faststart bool
	}{
		{name: "faststart_moov_before_mdat", faststart: true},
		{name: "non_faststart_mdat_before_moov", faststart: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := buildValidMP4(tc.faststart, nil, nil)
			info, err := ValidateMP4(bytes.NewReader(raw), DefaultMaxMP4Bytes)
			require.NoError(t, err)
			require.Equal(t, "isom", info.MajorBrand)
			require.Equal(t, 1, info.MdatCount)
			require.Greater(t, info.MdatBytes, int64(0))
			require.Equal(t, 1, info.VideoTracks)
			require.Equal(t, int64(len(raw)), info.TotalBytes)
		})
	}
}

func TestValidateMP4CompatibleBrandWhitelistAndExtendedSize(t *testing.T) {
	// Major brand not in whitelist, but compatible brand mp42 is allowed.
	ftyp := buildFtyp("qt  ", "mp42")
	dinf := buildBox("dinf", buildDref(buildSelfContainedURLBox()))
	mdia := buildBox("mdia", append(buildHdlr("vide"), buildBox("minf", dinf)...))
	moov := buildBox("moov", buildBox("trak", mdia))

	// Build a 64-bit extended-size mdat box.
	mdatPayload := []byte("extended-size-mdat-payload")
	mdat := make([]byte, 16+len(mdatPayload))
	binary.BigEndian.PutUint32(mdat[0:4], 1)
	copy(mdat[4:8], "mdat")
	binary.BigEndian.PutUint64(mdat[8:16], uint64(len(mdat)))
	copy(mdat[16:], mdatPayload)

	var raw bytes.Buffer
	_, _ = raw.Write(ftyp)
	_, _ = raw.Write(moov)
	_, _ = raw.Write(mdat)

	info, err := ValidateMP4(bytes.NewReader(raw.Bytes()), DefaultMaxMP4Bytes)
	require.NoError(t, err)
	require.Equal(t, int64(len(mdatPayload)), info.MdatBytes)
	require.Equal(t, 1, info.VideoTracks)
}

func TestValidateMP4RejectsSecurityVectors(t *testing.T) {
	t.Run("rejects_cmov_zlib_moov_bomb", func(t *testing.T) {
		cmov := buildBox("cmov", []byte("fake-zlib-compressed-moov"))
		raw := buildValidMP4(true, nil, cmov)
		_, err := ValidateMP4(bytes.NewReader(raw), DefaultMaxMP4Bytes)
		require.ErrorIs(t, err, ErrInvalidMP4)
		require.ErrorContains(t, err, "cmov")
	})

	t.Run("rejects_moov_over_4MiB", func(t *testing.T) {
		hugeFree := buildBox("free", make([]byte, MaxMoovBytes))
		raw := buildValidMP4(true, nil, hugeFree)
		_, err := ValidateMP4(bytes.NewReader(raw), DefaultMaxMP4Bytes)
		require.ErrorIs(t, err, ErrInvalidMP4)
		require.ErrorContains(t, err, "moov box exceeds")
	})

	t.Run("rejects_dref_external_url_without_self_contained_flag", func(t *testing.T) {
		extURL := buildFullBox("url ", 0, 0x000000, []byte("http://169.254.169.254/latest/meta-data\x00"))
		raw := buildValidMP4(true, buildDref(extURL), nil)
		_, err := ValidateMP4(bytes.NewReader(raw), DefaultMaxMP4Bytes)
		require.ErrorIs(t, err, ErrInvalidMP4)
		require.ErrorContains(t, err, "self-contained")
	})

	t.Run("rejects_dref_url_with_self_contained_flag_and_smuggled_uri", func(t *testing.T) {
		smuggledURL := buildFullBox("url ", 0, 0x000001, []byte("file:///etc/passwd\x00"))
		raw := buildValidMP4(true, buildDref(smuggledURL), nil)
		_, err := ValidateMP4(bytes.NewReader(raw), DefaultMaxMP4Bytes)
		require.ErrorIs(t, err, ErrInvalidMP4)
		require.ErrorContains(t, err, "external URI")
	})

	t.Run("rejects_dref_alis_and_rsrc_and_urn", func(t *testing.T) {
		for _, badType := range []string{"alis", "rsrc", "urn "} {
			badEntry := buildFullBox(badType, 0, 0x000001, []byte("ref"))
			raw := buildValidMP4(true, buildDref(badEntry), nil)
			_, err := ValidateMP4(bytes.NewReader(raw), DefaultMaxMP4Bytes)
			require.ErrorIs(t, err, ErrInvalidMP4, "type=%s", badType)
		}
	})

	t.Run("rejects_dref_hidden_inside_nested_udta_meta", func(t *testing.T) {
		extURL := buildFullBox("url ", 0, 0, []byte("http://internal.local/secret\x00"))
		for _, metaVer := range []byte{0, 1} {
			hiddenMeta := buildFullBox("meta", metaVer, 0, buildDref(extURL))
			udta := buildBox("udta", hiddenMeta)
			raw := buildValidMP4(true, nil, udta)
			_, err := ValidateMP4(bytes.NewReader(raw), DefaultMaxMP4Bytes)
			require.ErrorIs(t, err, ErrInvalidMP4)
		}
	})

	t.Run("rejects_m3u8_and_plain_text_disguise", func(t *testing.T) {
		m3u8 := []byte("#EXTM3U\n#EXT-X-VERSION:3\n#EXTINF:10.0,\nhttp://169.254.169.254/latest/meta-data\n#EXT-X-ENDLIST\n")
		_, err := ValidateMP4(bytes.NewReader(m3u8), DefaultMaxMP4Bytes)
		require.ErrorIs(t, err, ErrInvalidMP4)

		_, err = ValidateMP4(bytes.NewReader([]byte("<html><body>not a video</body></html>")), DefaultMaxMP4Bytes)
		require.ErrorIs(t, err, ErrInvalidMP4)
	})

	t.Run("rejects_nesting_depth_over_16", func(t *testing.T) {
		// moov is depth 1; wrapping 16 udta boxes puts innermost at depth 17 (>16).
		inner := buildBox("free", []byte("ok"))
		for i := 0; i < MaxBoxNestDepth; i++ {
			inner = buildBox("udta", inner)
		}
		raw := buildValidMP4(true, nil, inner)
		_, err := ValidateMP4(bytes.NewReader(raw), DefaultMaxMP4Bytes)
		require.ErrorIs(t, err, ErrInvalidMP4)
		require.ErrorContains(t, err, "nesting depth")
	})

	t.Run("rejects_duplicate_moov", func(t *testing.T) {
		base := buildValidMP4(true, nil, nil)
		extraMoov := buildBox("moov", buildBox("free", []byte("dup")))
		_, err := ValidateMP4(bytes.NewReader(append(base, extraMoov...)), DefaultMaxMP4Bytes)
		require.ErrorIs(t, err, ErrInvalidMP4)
		require.ErrorContains(t, err, "duplicate moov")
	})

	t.Run("rejects_audio_only_without_vide_track", func(t *testing.T) {
		dinf := buildBox("dinf", buildDref(buildSelfContainedURLBox()))
		mdia := buildBox("mdia", append(buildHdlr("soun"), buildBox("minf", dinf)...))
		moov := buildBox("moov", buildBox("trak", mdia))
		mdat := buildBox("mdat", []byte("audio-only"))
		var raw bytes.Buffer
		_, _ = raw.Write(buildFtyp("isom"))
		_, _ = raw.Write(moov)
		_, _ = raw.Write(mdat)
		_, err := ValidateMP4(bytes.NewReader(raw.Bytes()), DefaultMaxMP4Bytes)
		require.ErrorIs(t, err, ErrInvalidMP4)
		require.ErrorContains(t, err, "vide")
	})

	t.Run("rejects_missing_mdat_or_unsupported_brand", func(t *testing.T) {
		dinf := buildBox("dinf", buildDref(buildSelfContainedURLBox()))
		mdia := buildBox("mdia", append(buildHdlr("vide"), buildBox("minf", dinf)...))
		moov := buildBox("moov", buildBox("trak", mdia))

		// Missing mdat
		var noMdat bytes.Buffer
		_, _ = noMdat.Write(buildFtyp("isom"))
		_, _ = noMdat.Write(moov)
		_, err := ValidateMP4(bytes.NewReader(noMdat.Bytes()), DefaultMaxMP4Bytes)
		require.ErrorIs(t, err, ErrInvalidMP4)
		require.ErrorContains(t, err, "mdat")

		// Unsupported brand (heic)
		var badBrand bytes.Buffer
		_, _ = badBrand.Write(buildFtyp("heic", "mif1"))
		_, _ = badBrand.Write(moov)
		_, _ = badBrand.Write(buildBox("mdat", []byte("data")))
		_, err = ValidateMP4(bytes.NewReader(badBrand.Bytes()), DefaultMaxMP4Bytes)
		require.ErrorIs(t, err, ErrInvalidMP4)
		require.ErrorContains(t, err, "brand")
	})

	t.Run("rejects_truncated_and_oversized_files", func(t *testing.T) {
		raw := buildValidMP4(true, nil, nil)
		_, err := ValidateMP4(bytes.NewReader(raw[:len(raw)-3]), DefaultMaxMP4Bytes)
		require.ErrorIs(t, err, ErrInvalidMP4)

		_, err = ValidateMP4(bytes.NewReader(raw), int64(len(raw)-1))
		require.ErrorIs(t, err, ErrInvalidMP4)
	})

	t.Run("rejects_top_level_meta_and_udta_smuggling_and_dref", func(t *testing.T) {
		base := buildValidMP4(true, nil, nil)
		extURL := buildFullBox("url ", 0, 0, []byte("http://169.254.169.254/latest/meta-data\x00"))
		topMeta := buildFullBox("meta", 0, 0, buildBox("dinf", buildDref(extURL)))
		_, err := ValidateMP4(bytes.NewReader(append(append([]byte(nil), base...), topMeta...)), DefaultMaxMP4Bytes)
		require.ErrorIs(t, err, ErrInvalidMP4)

		topUdta := buildBox("udta", buildBox("rmra", buildBox("rdrf", []byte("http://evil.local"))))
		_, err = ValidateMP4(bytes.NewReader(append(append([]byte(nil), base...), topUdta...)), DefaultMaxMP4Bytes)
		require.ErrorIs(t, err, ErrInvalidMP4)

		topDref := buildDref(buildSelfContainedURLBox())
		_, err = ValidateMP4(bytes.NewReader(append(append([]byte(nil), base...), topDref...)), DefaultMaxMP4Bytes)
		require.ErrorIs(t, err, ErrInvalidMP4)

		// Legitimate top-level meta (e.g. iTunes hdlr + ilst) still passes.
		goodTopMeta := buildFullBox("meta", 0, 0, append(buildHdlr("mdir"), buildBox("ilst", buildBox("free", []byte("ok")))...))
		_, err = ValidateMP4(bytes.NewReader(append(append([]byte(nil), base...), goodTopMeta...)), DefaultMaxMP4Bytes)
		require.NoError(t, err)
	})

	t.Run("rejects_quicktime_meta_8byte_zero_placeholder_bypass", func(t *testing.T) {
		// QuickTime raw meta starting with an 8-byte box whose type is \x00\x00\x00\x00
		// followed by a malicious external dref must NOT be swallowed as size32==0.
		placeholder := make([]byte, 8)
		binary.BigEndian.PutUint32(placeholder[0:4], 8)
		extURL := buildFullBox("url ", 0, 0, []byte("http://169.254.169.254/latest\x00"))
		qtMeta := buildBox("meta", append(placeholder, buildDref(extURL)...))
		raw := buildValidMP4(true, nil, qtMeta)
		_, err := ValidateMP4(bytes.NewReader(raw), DefaultMaxMP4Bytes)
		require.ErrorIs(t, err, ErrInvalidMP4)
	})

	t.Run("rejects_malformed_meta_fail_closed", func(t *testing.T) {
		for _, payload := range [][]byte{
			[]byte("not-valid-boxes"),
			{0, 0, 0, 0, 0xde, 0xad, 0xbe, 0xef, 0xca, 0xfe, 0xba, 0xbe},
			{0, 0, 0, 12, 'f', 'r', 'e', 'e'}, // truncated child box
		} {
			badMeta := buildBox("meta", payload)
			raw := buildValidMP4(true, nil, badMeta)
			_, err := ValidateMP4(bytes.NewReader(raw), DefaultMaxMP4Bytes)
			require.ErrorIs(t, err, ErrInvalidMP4)
		}
	})

	t.Run("rejects_size64_max_int64_signed_overflow", func(t *testing.T) {
		ftyp := buildFtyp("isom")
		overflowMdat := make([]byte, 16)
		binary.BigEndian.PutUint32(overflowMdat[0:4], 1)
		copy(overflowMdat[4:8], "mdat")
		binary.BigEndian.PutUint64(overflowMdat[8:16], uint64(math.MaxInt64))
		raw := append(ftyp, overflowMdat...)
		_, err := ValidateMP4(bytes.NewReader(raw), DefaultMaxMP4Bytes)
		require.ErrorIs(t, err, ErrInvalidMP4)
		require.ErrorContains(t, err, "exceeds file size limit")
	})
}
