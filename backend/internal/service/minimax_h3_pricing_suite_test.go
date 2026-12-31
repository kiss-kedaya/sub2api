//go:build unit

package service

import (
	"bytes"
	"context"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestMiniMaxH3ResolutionParsingJSONAndMultipart(t *testing.T) {
	t.Run("size WxH mapping and resolution normalization", func(t *testing.T) {
		cases := []struct {
			body    string
			wantRes string
			wantErr bool
		}{
			{`{"model":"MiniMax-H3","prompt":"a"}`, "768p", false},
			{`{"model":"MiniMax-H3","prompt":"a","size":"854x480"}`, "480p", false},
			{`{"model":"MiniMax-H3","prompt":"a","size":"480x854"}`, "480p", false},
			{`{"model":"MiniMax-H3","prompt":"a","size":"1344x768"}`, "768p", false},
			{`{"model":"MiniMax-H3","prompt":"a","size":"1184x672"}`, "768p", false},
			{`{"model":"MiniMax-H3","prompt":"a","size":"1920x1080"}`, "1080p", false},
			{`{"model":"MiniMax-H3","prompt":"a","size":"2560x1088"}`, "1080p", false},
			{`{"model":"MiniMax-H3","prompt":"a","size":"2561x1088"}`, "768p", true},
			{`{"model":"MiniMax-H3","prompt":"a","size":"3840x2160"}`, "768p", true},
			{`{"model":"MiniMax-H3","prompt":"a","metadata":{"resolution":" 720P "}}`, "768p", false},
			{`{"model":"MiniMax-H3","prompt":"a","resolution":"1080P"}`, "1080p", false},
			{`{"model":"MiniMax-H3","prompt":"a","resolution":"  ","size":""}`, "768p", false},
			{`{"model":"MiniMax-H3","prompt":"a","size":"1344x768","metadata":{"resolution":"720p"},"resolution":"768P"}`, "768p", false},
			{`{"model":"MiniMax-H3","prompt":"a","size":"1344x768","resolution":"1080p"}`, "768p", true},
			{`{"model":"MiniMax-H3","prompt":"a","metadata":{"resolution":"480p"},"resolution":"1080p"}`, "480p", true},
			{`{"model":"MiniMax-H3","prompt":"a","resolution":"4k"}`, "768p", true},
			{`{"model":"MiniMax-H3","prompt":"a","resolution":768}`, "768p", true},
		}
		for _, tc := range cases {
			info, err := ParseMiniMaxH3Request([]byte(tc.body))
			require.NoError(t, err, "base parse must defer resolution rejection to pricing tier check: %s", tc.body)
			require.Equal(t, tc.wantRes, info.Resolution, tc.body)
			if tc.wantErr {
				require.Error(t, info.ResolutionErr, tc.body)
			} else {
				require.NoError(t, info.ResolutionErr, tc.body)
			}
		}
	})

	t.Run("multipart resolution parsing, conflict detection, and media counting", func(t *testing.T) {
		buildMP := func(fields [][2]string, files []struct {
			field, name, ct, data string
		}) ([]byte, string) {
			var buf bytes.Buffer
			mw := multipart.NewWriter(&buf)
			for _, kv := range fields {
				require.NoError(t, mw.WriteField(kv[0], kv[1]))
			}
			for _, f := range files {
				h := make(textproto.MIMEHeader)
				h.Set("Content-Disposition", `form-data; name="`+f.field+`"; filename="`+f.name+`"`)
				if f.ct != "" {
					h.Set("Content-Type", f.ct)
				}
				p, err := mw.CreatePart(h)
				require.NoError(t, err)
				_, err = p.Write([]byte(f.data))
				require.NoError(t, err)
			}
			require.NoError(t, mw.Close())
			return buf.Bytes(), mw.FormDataContentType()
		}

		// Consistent resolution + metadata image_url + uploaded ref image + ref video
		body, ct := buildMP(
			[][2]string{
				{"model", "MiniMax-H3"},
				{"prompt", "waves"},
				{"seconds", "6"},
				{"size", "1920x1080"},
				{"metadata", `{"resolution":"1080p","content":[{"type":"image_url","image_url":{"url":"https://img.example/1.png"},"role":"first_frame"},{"type":"video_url","video_url":{"url":"https://vid.example/ref.mp4"},"role":"reference_video"}]}`},
			},
			[]struct{ field, name, ct, data string }{
				{field: "input_reference", name: "ref.jpg", ct: "application/octet-stream", data: "jpg"},
				{field: "reference_image", name: "extra.png", ct: "image/png", data: "png"},
			},
		)
		info, err := ParseMiniMaxH3RequestWithContentType(ct, body)
		require.NoError(t, err)
		require.Equal(t, "1080p", info.Resolution)
		require.NoError(t, info.ResolutionErr)
		require.Equal(t, 3, info.TotalInputImageCount())
		require.True(t, info.HasInputVideo)

		// Video file uploaded under input_reference counts as video, NOT image
		bodyVidFile, ctVidFile := buildMP(
			[][2]string{{"model", "MiniMax-H3"}, {"prompt", "waves"}, {"seconds", "5"}},
			[]struct{ field, name, ct, data string }{
				{field: "input_reference", name: "clip.mp4", ct: "video/mp4", data: "mp4"},
			},
		)
		infoVidFile, err := ParseMiniMaxH3RequestWithContentType(ctVidFile, bodyVidFile)
		require.NoError(t, err)
		require.Equal(t, 0, infoVidFile.TotalInputImageCount())
		require.True(t, infoVidFile.HasInputVideo)

		// Conflicting size vs resolution in multipart
		bodyConflict, ctConflict := buildMP(
			[][2]string{{"model", "MiniMax-H3"}, {"prompt", "waves"}, {"seconds", "5"}, {"size", "854x480"}, {"resolution", "1080p"}},
			nil,
		)
		infoConflict, err := ParseMiniMaxH3RequestWithContentType(ctConflict, bodyConflict)
		require.NoError(t, err)
		require.Error(t, infoConflict.ResolutionErr)
	})

	t.Run("QuoteMiniMaxH3VideoForRequest enforces resolution errors only when resolution tiers are configured", func(t *testing.T) {
		infoConflict, err := ParseMiniMaxH3Request([]byte(`{"model":"MiniMax-H3","prompt":"a","seconds":5,"size":"3840x2160"}`))
		require.NoError(t, err)
		require.Error(t, infoConflict.ResolutionErr)

		// Legacy per_second group keeps legacy behavior (does not reject unrecognized size).
		legacyPrices := map[string]map[string]float64{MiniMaxH3PriceFamily: {MiniMaxH3PerSecond: 0.02}}
		q, err := QuoteMiniMaxH3VideoForRequest(legacyPrices, infoConflict)
		require.NoError(t, err)
		require.InDelta(t, 0.10, q, 1e-9)

		// Resolution-tiered group rejects before upstream.
		tieredPrices := map[string]map[string]float64{MiniMaxH3PriceFamily: {"480p": 0.01, "768p": 0.02, "1080p": 0.05}}
		_, err = QuoteMiniMaxH3VideoForRequest(tieredPrices, infoConflict)
		require.Error(t, err)
	})
}

func TestMiniMaxH3QuoteResolutionPrecedenceAndExplicitFree(t *testing.T) {
	tiered := map[string]map[string]float64{
		MiniMaxH3PriceFamily: {"480p": 0.01, "768p": 0.02, "1080p": 0.05},
	}
	q480, err := QuoteMiniMaxH3Video(tiered, 5, "480p")
	require.NoError(t, err)
	require.InDelta(t, 0.05, q480, 1e-9)

	q768Default, err := QuoteMiniMaxH3Video(tiered, 6, "")
	require.NoError(t, err)
	require.InDelta(t, 0.12, q768Default, 1e-9)

	q720Mapped, err := QuoteMiniMaxH3Video(tiered, 6, "720p")
	require.NoError(t, err)
	require.InDelta(t, 0.12, q720Mapped, 1e-9)

	q1080, err := QuoteMiniMaxH3Video(tiered, 10, "1080p")
	require.NoError(t, err)
	require.InDelta(t, 0.50, q1080, 1e-9)

	// Explicit 0 resolution tier is free; missing resolution tier rejects instead of billing 0.
	partial := map[string]map[string]float64{
		MiniMaxH3PriceFamily: {"480p": 0, "1080p": 0.05},
	}
	qFree, err := QuoteMiniMaxH3Video(partial, 5, "480p")
	require.NoError(t, err)
	require.Zero(t, qFree)
	_, err = QuoteMiniMaxH3Video(partial, 5, "768p")
	require.ErrorContains(t, err, "768p")

	key := &APIKey{Group: &Group{VideoModelPrices: partial}}
	require.True(t, hasExplicitFreeMiniMaxH3Price(key, 5, "480p"))
	require.False(t, hasExplicitFreeMiniMaxH3Price(key, 5, "768p"))
}

func TestVideoModelPricesSaveValidationVsHistoricalRead(t *testing.T) {
	// Historical read via NormalizeVideoModelPrices preserves valid H3 resolution keys
	// and drops unknown keys with warning instead of failing.
	norm := NormalizeVideoModelPrices(map[string]map[string]float64{
		MiniMaxH3PriceFamily: {"480P": 0.01, " 768p ": 0.02, "1080p": 0.05, "per_second": 0.03, "4k": 0.99},
	})
	require.Equal(t, map[string]float64{
		"480p":       0.01,
		"768p":       0.02,
		"1080p":      0.05,
		"per_second": 0.03,
	}, norm[MiniMaxH3PriceFamily])

	// Strict save validation rejects invalid key, duplicate normalized keys, negative/NaN/Inf.
	require.NoError(t, ValidateVideoModelPrices(map[string]map[string]float64{
		MiniMaxH3PriceFamily: {"480p": 0, "768p": 0.02, "1080p": 0.05, "per_second": 0.03},
	}))
	errInvalidKey := ValidateVideoModelPrices(map[string]map[string]float64{
		MiniMaxH3PriceFamily: {"720p": 0.02},
	})
	require.Error(t, errInvalidKey)
	require.Contains(t, errInvalidKey.Error(), "720p")

	errDup := ValidateVideoModelPrices(map[string]map[string]float64{
		MiniMaxH3PriceFamily: {"480P": 0.01, "480p": 0.02},
	})
	require.Error(t, errDup)
	require.Contains(t, errDup.Error(), "480p")

	errNeg := ValidateVideoModelPrices(map[string]map[string]float64{
		MiniMaxH3PriceFamily: {"768p": -0.01},
	})
	require.Error(t, errNeg)
	require.Contains(t, errNeg.Error(), "768p")

	errInf := ValidateVideoModelPrices(map[string]map[string]float64{
		MiniMaxH3PriceFamily: {"1080p": math.Inf(1)},
	})
	require.Error(t, errInf)
	require.Contains(t, errInf.Error(), "1080p")

	// AdminService CreateGroup / UpdateGroup enforce strict save validation.
	repo := &groupRepoStubForAdmin{
		getByID: &Group{ID: 10, Name: "h3", Platform: PlatformMiniMax, Status: StatusActive},
	}
	adminSvc := &adminServiceImpl{groupRepo: repo}
	_, err := adminSvc.CreateGroup(context.Background(), &CreateGroupInput{
		Name:             "h3-bad",
		Platform:         PlatformMiniMax,
		RateMultiplier:   1,
		VideoModelPrices: map[string]map[string]float64{MiniMaxH3PriceFamily: {"bad_tier": 0.1}},
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "bad_tier")

	_, err = adminSvc.UpdateGroup(context.Background(), 10, &UpdateGroupInput{
		VideoModelPrices: map[string]map[string]float64{MiniMaxH3PriceFamily: {"480P": 0.01, "480p": 0.02}},
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "480p")

	// Subsite self-operated save validation enforces the same rules.
	require.Error(t, validateSubsiteVideoModelPrices(map[string]map[string]float64{
		MiniMaxH3PriceFamily: {"720p": 0.02},
	}))
}

func TestChannelVideoPricingInputImageAndVideoValidationAndCNY(t *testing.T) {
	freeOne := 1
	imgPrice := 7.14
	reserve10 := 10
	negInt := -1
	negFloat := -0.1
	zeroInt := 0

	vp := &ChannelVideoPricing{
		InputImageFreeCount:      &freeOne,
		InputImagePrice:          &imgPrice,
		InputVideoPrices:         map[string]float64{"768P": 7.14, "1080p": 14.28},
		InputVideoReserveSeconds: &reserve10,
	}
	require.False(t, vp.IsEmpty())
	cloned := vp.Clone()
	cloned.InputVideoPrices["768P"] = 999
	require.Equal(t, 7.14, vp.InputVideoPrices["768P"])

	// Validation normalizes keys in-place.
	require.NoError(t, ValidateChannelVideoPricing(vp))
	require.Equal(t, map[string]float64{"768p": 7.14, "1080p": 14.28}, vp.InputVideoPrices)

	// CNY conversion converts both input_image_price and input_video_prices.
	entry := &ChannelModelPricing{
		BillingMode:     BillingModeVideo,
		PricingCurrency: PricingCurrencyCNY,
		VideoPricing:    vp,
	}
	require.True(t, hasConfiguredChannelPricingValues(entry))
	converted := ConvertChannelPricingToBalanceUnits(entry, nil) // default 7.14
	require.InDelta(t, 1.0, *converted.VideoPricing.InputImagePrice, 1e-9)
	require.InDelta(t, 1.0, converted.VideoPricing.InputVideoPrices["768p"], 1e-9)
	require.InDelta(t, 2.0, converted.VideoPricing.InputVideoPrices["1080p"], 1e-9)

	// Validation rejections:
	require.Error(t, ValidateChannelVideoPricing(&ChannelVideoPricing{InputImageFreeCount: &negInt}))
	require.Error(t, ValidateChannelVideoPricing(&ChannelVideoPricing{InputImagePrice: &negFloat}))
	require.Error(t, ValidateChannelVideoPricing(&ChannelVideoPricing{InputVideoReserveSeconds: &negInt}))
	require.Error(t, ValidateChannelVideoPricing(&ChannelVideoPricing{
		InputVideoPrices:         map[string]float64{"768P": 0.1, "768p": 0.2},
		InputVideoReserveSeconds: &reserve10,
	}))
	// Positive input_video_prices without reserve seconds or with reserve=0 must fail.
	require.Error(t, ValidateChannelVideoPricing(&ChannelVideoPricing{
		InputVideoPrices: map[string]float64{"768p": 0.1},
	}))
	require.Error(t, ValidateChannelVideoPricing(&ChannelVideoPricing{
		InputVideoPrices:         map[string]float64{"768p": 0.1},
		InputVideoReserveSeconds: &zeroInt,
	}))
	// Explicit 0 input_video_prices without reserve seconds is valid (free).
	require.NoError(t, ValidateChannelVideoPricing(&ChannelVideoPricing{
		InputVideoPrices: map[string]float64{"768p": 0},
	}))
}

func TestMiniMaxH3StatusExtractsInputSecondsWithoutStrippingResponse(t *testing.T) {
	t.Run("positive input_seconds preserved in response", func(t *testing.T) {
		raw := `{"id":"task-1","object":"video","status":"completed","usage":{"input_seconds":7.5,"output_seconds":5}}`
		upstream := &grokMediaContentUpstreamStub{response: grokMediaContentStatusResponse(raw)}
		svc := &OpenAIGatewayService{httpUpstream: upstream}
		c, w := grokMediaContentTestContext(http.MethodGet, "/v1/videos/task-1", nil)
		result, err := svc.ForwardMiniMaxH3(context.Background(), c, miniMaxH3TestAccount(), MiniMaxH3EndpointStatus, MiniMaxH3TaskKey("task-1"), nil)
		require.NoError(t, err)
		require.Equal(t, 1, result.VideoCount)
		require.NotNil(t, result.VideoInputSeconds)
		require.InDelta(t, 7.5, *result.VideoInputSeconds, 1e-9)
		require.Equal(t, 7.5, gjson.Get(w.Body.String(), "usage.input_seconds").Float(), "client response must retain usage.input_seconds")
	})

	t.Run("explicit zero input_seconds distinguished from missing or invalid", func(t *testing.T) {
		zeroRaw := `{"id":"task-0","object":"video","status":"completed","usage":{"input_seconds":0}}`
		svc := &OpenAIGatewayService{httpUpstream: &grokMediaContentUpstreamStub{response: grokMediaContentStatusResponse(zeroRaw)}}
		c, _ := grokMediaContentTestContext(http.MethodGet, "/v1/videos/task-0", nil)
		resZero, err := svc.ForwardMiniMaxH3(context.Background(), c, miniMaxH3TestAccount(), MiniMaxH3EndpointStatus, MiniMaxH3TaskKey("task-0"), nil)
		require.NoError(t, err)
		require.NotNil(t, resZero.VideoInputSeconds)
		require.Zero(t, *resZero.VideoInputSeconds)

		for _, bad := range []string{
			`{"id":"t","object":"video","status":"completed"}`,
			`{"id":"t","object":"video","status":"completed","usage":{}}`,
			`{"id":"t","object":"video","status":"completed","usage":{"input_seconds":null}}`,
			`{"id":"t","object":"video","status":"completed","usage":{"input_seconds":"5"}}`,
			`{"id":"t","object":"video","status":"completed","usage":{"input_seconds":-2}}`,
		} {
			svcBad := &OpenAIGatewayService{httpUpstream: &grokMediaContentUpstreamStub{response: grokMediaContentStatusResponse(bad)}}
			cb, _ := grokMediaContentTestContext(http.MethodGet, "/v1/videos/t", nil)
			resBad, err := svcBad.ForwardMiniMaxH3(context.Background(), cb, miniMaxH3TestAccount(), MiniMaxH3EndpointStatus, MiniMaxH3TaskKey("t"), nil)
			require.NoError(t, err)
			require.Nil(t, resBad.VideoInputSeconds, bad)
		}
	})
}

func TestMiniMaxH3DurableBillingCombo_ResolutionImagesInputVideoAndTimePricing(t *testing.T) {
	shanghai := time.FixedZone("Asia/Shanghai", 8*3600)
	peakTime := time.Date(2026, 12, 30, 10, 0, 0, 0, shanghai) // 2.0x time pricing

	newFixture := func(t *testing.T, inputVideoPrices map[string]float64, reserveSec int) (*OpenAIGatewayService, *mediaJobMemoryRepo, *OpenAIRecordUsageInput, GrokVideoPendingBilling, *ChannelModelPricing, *ChannelService) {
		t.Helper()
		svc, repo, input, _ := newMediaBillingServiceTest(t)
		input.Account.Platform = PlatformMiniMax
		input.APIKey.Group.Platform = PlatformMiniMax
		input.APIKey.Group.VideoRateIndependent = true
		input.APIKey.Group.VideoRateMultiplier = 1.5
		input.APIKey.Group.VideoModelPrices = map[string]map[string]float64{
			MiniMaxH3PriceFamily: {"480p": 0.01, "768p": 0.02, "1080p": 0.05},
		}
		free1 := 1
		imgPrice := 0.05
		card := ChannelModelPricing{
			Platform:    PlatformMiniMax,
			Models:      []string{"minimax-h3"},
			BillingMode: BillingModeVideo,
			VideoPricing: &ChannelVideoPricing{
				InputImageFreeCount:      &free1,
				InputImagePrice:          &imgPrice,
				InputVideoPrices:         inputVideoPrices,
				InputVideoReserveSeconds: &reserveSec,
			},
			TimePricing: &ChannelTimePricing{
				Timezone: "Asia/Shanghai",
				Periods:  []ChannelTimePricingPeriod{{StartTime: "09:00", EndTime: "12:00", Multiplier: 2.0}},
			},
		}
		ch := Channel{
			ID:           501,
			Name:         "minimax-h3-channel",
			Status:       StatusActive,
			GroupIDs:     []int64{input.APIKey.Group.ID},
			ModelPricing: []ChannelModelPricing{card},
		}
		chRepo := &mockChannelRepository{
			listAllFn: func(context.Context) ([]Channel, error) {
				return []Channel{ch}, nil
			},
			getGroupPlatformsFn: func(context.Context, []int64) (map[int64]string, error) {
				return map[int64]string{input.APIKey.Group.ID: PlatformMiniMax}, nil
			},
		}
		chSvc := NewChannelService(chRepo, nil, nil, nil, nil)
		svc.channelService = chSvc
		svc.resolver = NewModelPricingResolver(chSvc, svc.billingService)
		input.PricingAt = peakTime
		input.Result = &OpenAIForwardResult{Model: "h3-alias", BillingModel: "h3-alias", UpstreamModel: "MiniMax-H3"}

		quote, err := QuoteMiniMaxH3Video(input.APIKey.Group.VideoModelPrices, 5, "768p")
		require.NoError(t, err)
		require.InDelta(t, 0.10, quote, 1e-9)

		pending := GrokVideoPendingBilling{
			Provider:             VideoProviderMiniMaxH3,
			MiniMaxH3BaseCost:    &quote,
			GroupID:              input.APIKey.Group.ID,
			BindingGroupID:       9,
			Model:                "h3-alias",
			BillingModel:         "h3-alias",
			UpstreamModel:        "MiniMax-H3",
			VideoResolution:      "768p",
			VideoDurationSeconds: 5,
			VideoInputImageCount: 3, // 3 images - 1 free = 2 * $0.05 = $0.10 (NO timeMult!)
			HasInputVideo:        true,
			CreatedAt:            time.Now().Format(time.RFC3339Nano),
		}
		return svc, repo, input, pending, &ch.ModelPricing[0], chSvc
	}

	// Math reference for 768p (output = 5*0.02 = 0.10, inputVideoUnit = 0.03/s, reserve = 10s,
	// timeMult = 2.0, imageSurcharge = (3-1)*0.05 = 0.10 [NOT multiplied by timeMult], rateMult = 1.5):
	//   Reserve: TotalCost = (0.10 + 10*0.03)*2.0 + 0.10 = 0.90; ActualCost = 0.90 * 1.5 = 1.35
	//   Settle(4s): TotalCost = (0.10 + 4*0.03)*2.0 + 0.10 = 0.54; ActualCost = 0.54 * 1.5 = 0.81 (refund 0.54)
	//   Settle(0s): TotalCost = (0.10 + 0)*2.0 + 0.10 = 0.30; ActualCost = 0.30 * 1.5 = 0.45
	//   Settle(14s): TotalCost = (0.10 + 14*0.03)*2.0 + 0.10 = 1.14; ActualCost = 1.14 * 1.5 = 1.71
	t.Run("partial refund on lower input_seconds and mid-flight price edit isolation", func(t *testing.T) {
		svc, repo, input, pending, card, chSvc := newFixture(t, map[string]float64{"480p": 0.01, "768p": 0.03}, 10)
		ctx := context.Background()
		job, err := svc.CreateGrokVideoBillingJob(ctx, input, pending)
		require.NoError(t, err)
		require.InDelta(t, 1.35, job.ReservedAmount, 1e-8)
		require.NoError(t, svc.SubmitGrokVideoBillingJob(ctx, job, MiniMaxH3TaskKey("combo-refund"), pending))

		// Mutate group & channel prices mid-flight and invalidate channel cache; frozen snapshot must win.
		input.APIKey.Group.VideoModelPrices[MiniMaxH3PriceFamily]["768p"] = 9.99
		card.VideoPricing.InputVideoPrices["768p"] = 9.99
		newImg := 9.99
		card.VideoPricing.InputImagePrice = &newImg
		chSvc.InvalidateCache()

		stored, err := repo.GetMediaBillingJob(ctx, 42, 71, MiniMaxH3TaskKey("combo-refund"))
		require.NoError(t, err)
		actualIn := 4.0
		require.NoError(t, svc.SettleGrokVideoBillingJob(ctx, stored, &OpenAIForwardResult{
			VideoCount: 1, VideoStatus: "completed", VideoInputSeconds: &actualIn,
		}))
		done, err := repo.GetMediaBillingJobByID(ctx, job.ID)
		require.NoError(t, err)
		require.Equal(t, MediaBillingDone, done.Status)
		require.InDelta(t, 0.54, done.Intent.Usage.TotalCost, 1e-8)
		require.InDelta(t, 0.81, done.Intent.Usage.ActualCost, 1e-8)
		require.InDelta(t, 100.0-0.81, repo.balance, 1e-8)
		require.Equal(t, 1, repo.applied)

		// Duplicate settlement / content download is idempotent.
		require.NoError(t, svc.SettleGrokVideoBillingJob(ctx, done, &OpenAIForwardResult{VideoCount: 1}))
		require.Equal(t, 1, repo.applied)
	})

	t.Run("explicit zero input_seconds settles at 0s", func(t *testing.T) {
		svc, repo, input, pending, _, _ := newFixture(t, map[string]float64{"768p": 0.03}, 10)
		ctx := context.Background()
		job, err := svc.CreateGrokVideoBillingJob(ctx, input, pending)
		require.NoError(t, err)
		require.NoError(t, svc.SubmitGrokVideoBillingJob(ctx, job, MiniMaxH3TaskKey("combo-zero"), pending))
		stored, err := repo.GetMediaBillingJob(ctx, 42, 71, MiniMaxH3TaskKey("combo-zero"))
		require.NoError(t, err)
		zero := 0.0
		require.NoError(t, svc.SettleGrokVideoBillingJob(ctx, stored, &OpenAIForwardResult{
			VideoCount: 1, VideoStatus: "completed", VideoInputSeconds: &zero,
		}))
		done, err := repo.GetMediaBillingJobByID(ctx, job.ID)
		require.NoError(t, err)
		require.InDelta(t, 0.30, done.Intent.Usage.TotalCost, 1e-8)
		require.InDelta(t, 0.45, done.Intent.Usage.ActualCost, 1e-8)
		require.InDelta(t, 100.0-0.45, repo.balance, 1e-8)
	})

	t.Run("overage input_seconds charges delta above reserve", func(t *testing.T) {
		svc, repo, input, pending, _, _ := newFixture(t, map[string]float64{"768p": 0.03}, 10)
		ctx := context.Background()
		job, err := svc.CreateGrokVideoBillingJob(ctx, input, pending)
		require.NoError(t, err)
		require.NoError(t, svc.SubmitGrokVideoBillingJob(ctx, job, MiniMaxH3TaskKey("combo-over"), pending))
		stored, err := repo.GetMediaBillingJob(ctx, 42, 71, MiniMaxH3TaskKey("combo-over"))
		require.NoError(t, err)
		over := 14.0
		require.NoError(t, svc.SettleGrokVideoBillingJob(ctx, stored, &OpenAIForwardResult{
			VideoCount: 1, VideoStatus: "completed", VideoInputSeconds: &over,
		}))
		done, err := repo.GetMediaBillingJobByID(ctx, job.ID)
		require.NoError(t, err)
		require.InDelta(t, 1.14, done.Intent.Usage.TotalCost, 1e-8)
		require.InDelta(t, 1.71, done.Intent.Usage.ActualCost, 1e-8)
		require.InDelta(t, 100.0-1.71, repo.balance, 1e-8)
	})

	t.Run("missing input_seconds falls back to reserve seconds with warn log", func(t *testing.T) {
		svc, repo, input, pending, _, _ := newFixture(t, map[string]float64{"768p": 0.03}, 10)
		ctx := context.Background()
		job, err := svc.CreateGrokVideoBillingJob(ctx, input, pending)
		require.NoError(t, err)
		require.NoError(t, svc.SubmitGrokVideoBillingJob(ctx, job, MiniMaxH3TaskKey("combo-missing"), pending))
		stored, err := repo.GetMediaBillingJob(ctx, 42, 71, MiniMaxH3TaskKey("combo-missing"))
		require.NoError(t, err)

		sink, cleanupLog := captureStructuredLog(t)
		defer cleanupLog()
		require.NoError(t, svc.SettleGrokVideoBillingJob(ctx, stored, &OpenAIForwardResult{
			VideoCount: 1, VideoStatus: "completed", VideoInputSeconds: nil,
		}))
		done, err := repo.GetMediaBillingJobByID(ctx, job.ID)
		require.NoError(t, err)
		require.InDelta(t, 1.35, done.Intent.Usage.ActualCost, 1e-8)
		require.True(t, sink.ContainsMessageAtLevel("media_billing.input_video_seconds_fallback_to_reserve", "warn"))
	})

	t.Run("failed task releases full reserve including add-ons", func(t *testing.T) {
		svc, repo, input, pending, _, _ := newFixture(t, map[string]float64{"768p": 0.03}, 10)
		ctx := context.Background()
		job, err := svc.CreateGrokVideoBillingJob(ctx, input, pending)
		require.NoError(t, err)
		require.InDelta(t, 1.35, job.ReservedAmount, 1e-8)
		require.NoError(t, svc.SubmitGrokVideoBillingJob(ctx, job, MiniMaxH3TaskKey("combo-fail"), pending))
		stored, err := repo.GetMediaBillingJob(ctx, 42, 71, MiniMaxH3TaskKey("combo-fail"))
		require.NoError(t, err)
		require.NoError(t, svc.SettleGrokVideoBillingJob(ctx, stored, &OpenAIForwardResult{VideoStatus: "failed"}))
		require.InDelta(t, 100.0, repo.balance, 1e-8)
	})

	t.Run("missing resolution price in input_video_prices rejects before upstream; explicit 0 is free", func(t *testing.T) {
		svc, _, input, pending, _, _ := newFixture(t, map[string]float64{"480p": 0.01, "768p": 0.03}, 10)
		pending.VideoResolution = "1080p"
		_, err := svc.CreateGrokVideoBillingJob(context.Background(), input, pending)
		require.ErrorContains(t, err, "1080p")

		// Explicit 0 for 1080p is free -> reserve only output (5*0.05*2.0) + image (0.10) = 0.60 * 1.5 = 0.90.
		svcFree, _, inputFree, pendingFree, _, _ := newFixture(t, map[string]float64{"1080p": 0}, 0)
		q1080, qErr := QuoteMiniMaxH3Video(inputFree.APIKey.Group.VideoModelPrices, 5, "1080p")
		require.NoError(t, qErr)
		pendingFree.MiniMaxH3BaseCost = &q1080
		pendingFree.VideoResolution = "1080p"
		job, err := svcFree.CreateGrokVideoBillingJob(context.Background(), inputFree, pendingFree)
		require.NoError(t, err)
		require.InDelta(t, 0.90, job.ReservedAmount, 1e-8)
	})
}

func TestNonMiniMaxH3PerSecondVideoDoesNotScaleImageOrInputVideoByOutputSeconds(t *testing.T) {
	svc, repo, input, _ := newMediaBillingServiceTest(t)
	input.Account.Platform = PlatformOpenAI
	input.APIKey.Group.Platform = PlatformOpenAI
	input.APIKey.Group.RateMultiplier = 1.0
	input.APIKey.Group.VideoRateIndependent = false
	input.APIKey.Group.VideoRateMultiplier = 1.0
	input.APIKey.Group.VideoModelPrices = nil

	perSec := 0.10
	free1 := 1
	imgPrice := 0.50
	reserve8 := 8
	input.APIKey.Group.ModelPricing = []ChannelModelPricing{{
		Platform:        PlatformOpenAI,
		Models:          []string{"kling-v2"},
		BillingMode:     BillingModeVideo,
		PerRequestPrice: &perSec,
		VideoPricing: &ChannelVideoPricing{
			Unit:                     ChannelVideoUnitPerSecond,
			InputImageFreeCount:      &free1,
			InputImagePrice:          &imgPrice,
			InputVideoPrices:         map[string]float64{"720p": 0.05},
			InputVideoReserveSeconds: &reserve8,
		},
	}}
	svc.resolver = NewModelPricingResolver(nil, svc.billingService)
	input.Result = &OpenAIForwardResult{Model: "kling-v2", BillingModel: "kling-v2"}

	pending := GrokVideoPendingBilling{
		Provider:             VideoProviderSeedance,
		GroupID:              input.APIKey.Group.ID,
		BindingGroupID:       9,
		Model:                "kling-v2",
		BillingModel:         "kling-v2",
		VideoResolution:      "720p",
		VideoDurationSeconds: 6,
		VideoInputImageCount: 3, // (3-1)*0.50 = 1.00 once per task (NOT * outputSeconds)
		HasInputVideo:        true,
		CreatedAt:            time.Now().Format(time.RFC3339Nano),
	}
	ctx := context.Background()
	job, err := svc.CreateGrokVideoBillingJob(ctx, input, pending)
	require.NoError(t, err)
	// Reserve: 6*0.10 (output) + 8*0.05 (input video) + 1.00 (images) = 2.00
	require.InDelta(t, 2.00, job.ReservedAmount, 1e-8)
	require.NoError(t, svc.SubmitGrokVideoBillingJob(ctx, job, SeedanceTaskKey("non-h3-addons"), pending))

	stored, err := repo.GetMediaBillingJob(ctx, 42, 71, SeedanceTaskKey("non-h3-addons"))
	require.NoError(t, err)
	actualIn := 4.0
	require.NoError(t, svc.SettleGrokVideoBillingJob(ctx, stored, &OpenAIForwardResult{
		VideoCount:           1,
		VideoStatus:          "succeeded",
		VideoDurationSeconds: 10, // output grew from 6s to 10s
		VideoInputSeconds:    &actualIn,
	}))
	done, err := repo.GetMediaBillingJobByID(ctx, job.ID)
	require.NoError(t, err)
	// Settle: 10*0.10 (output) + 4*0.05 (input video) + 1.00 (images, NOT 10*1.00!) = 2.20
	require.InDelta(t, 2.20, done.Intent.Usage.TotalCost, 1e-8)
	require.InDelta(t, 2.20, done.Intent.Usage.ActualCost, 1e-8)
	require.InDelta(t, 100.0-2.20, repo.balance, 1e-8)
}

func TestVideoAddonsNonDurableParityFrozenZeroAndPlazaDisplay(t *testing.T) {
	t.Run("frozen zero surcharge and 1x timeMult never fall back to live channel edit", func(t *testing.T) {
		svc, _, input, _ := newMediaBillingServiceTest(t)
		imgPrice := 9.99
		ch := Channel{
			ID: 601, Name: "h3-ch", Status: StatusActive, GroupIDs: []int64{input.APIKey.Group.ID},
			ModelPricing: []ChannelModelPricing{{
				Platform:    PlatformMiniMax,
				Models:      []string{"minimax-h3"},
				BillingMode: BillingModeVideo,
				VideoPricing: &ChannelVideoPricing{
					InputImagePrice: &imgPrice,
				},
				TimePricing: &ChannelTimePricing{
					Timezone: "Asia/Shanghai",
					Periods:  []ChannelTimePricingPeriod{{StartTime: "00:00", EndTime: "23:59", Multiplier: 3.0}},
				},
			}},
		}
		chSvc := NewChannelService(&mockChannelRepository{
			listAllFn: func(context.Context) ([]Channel, error) { return []Channel{ch}, nil },
			getGroupPlatformsFn: func(context.Context, []int64) (map[int64]string, error) {
				return map[int64]string{input.APIKey.Group.ID: PlatformMiniMax}, nil
			},
		}, nil, nil, nil, nil)
		svc.channelService = chSvc
		svc.resolver = NewModelPricingResolver(chSvc, svc.billingService)

		base := 0.20
		zeroImg := 0.0
		oneTM := 1.0
		res := &OpenAIForwardResult{
			VideoCount:               1,
			VideoProvider:            VideoProviderMiniMaxH3,
			MiniMaxH3BaseCost:        &base,
			VideoInputImageCount:     4,
			VideoInputImageSurcharge: &zeroImg,
			VideoTimeMultiplier:      &oneTM,
			VideoAddonsFrozen:        true,
		}
		shanghai := time.FixedZone("Asia/Shanghai", 8*3600)
		cost := svc.calculateOpenAIVideoCostAt(context.Background(), "minimax-h3", input.APIKey, res, 1.0, time.Date(2026, 12, 30, 10, 0, 0, 0, shanghai))
		require.InDelta(t, 0.20, cost.TotalCost, 1e-8)
		require.InDelta(t, 0.20, cost.ActualCost, 1e-8)
	})

	t.Run("non-durable group video price merges frozen channel add-ons and logs fallback warn", func(t *testing.T) {
		svc, _, input, _ := newMediaBillingServiceTest(t)
		input.APIKey.Group.VideoModelPrices = map[string]map[string]float64{
			VideoPriceFamilyGrokImagineVideo: {"720p": 0.10},
		}
		imgSurcharge := 0.50
		inUnit := 0.05
		tm := 1.0
		res := &OpenAIForwardResult{
			RequestID:                "req-nd-1",
			VideoCount:               1,
			VideoResolution:          "720p",
			VideoDurationSeconds:     6,
			VideoInputImageSurcharge: &imgSurcharge,
			VideoHasInputVideo:       true,
			VideoInputUnitPrice:      &inUnit,
			VideoInputReserveSeconds: 8,
			VideoTimeMultiplier:      &tm,
			VideoAddonsFrozen:        true,
		}
		sink, cleanupLog := captureStructuredLog(t)
		defer cleanupLog()
		cost := svc.calculateOpenAIVideoCostAt(context.Background(), "grok-imagine-video", input.APIKey, res, 1.0, time.Time{})
		// Output: 6 * 0.10 = 0.60; Input video fallback reserve: 8 * 0.05 = 0.40; Image: 0.50 -> Total 1.50
		require.InDelta(t, 1.50, cost.TotalCost, 1e-8)
		require.InDelta(t, 1.50, cost.ActualCost, 1e-8)
		require.True(t, sink.ContainsMessageAtLevel("media_billing.input_video_seconds_fallback_to_reserve", "warn"))
	})

	t.Run("non-H3 multipart metadata and video_url objects are not miscounted as images", func(t *testing.T) {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		require.NoError(t, mw.WriteField("model", "grok-imagine-video"))
		require.NoError(t, mw.WriteField("input_reference", `{"type":"video_url","video_url":{"url":"https://vid.example/ref.mp4"}}`))
		require.NoError(t, mw.WriteField("metadata", `{"content":[{"type":"image_url","image_url":{"url":"https://img.example/1.png"}},{"type":"video_url","video_url":{"url":"https://vid.example/2.mp4"}}]}`))
		require.NoError(t, mw.Close())

		info := ParseGrokMediaRequest(mw.FormDataContentType(), buf.Bytes())
		require.True(t, info.HasInputVideo)
		require.Equal(t, 1, info.TotalInputImageCount())
	})

	t.Run("model plaza displays multi-key MiniMax-H3 resolution tiers", func(t *testing.T) {
		g := &Group{
			VideoModelPrices: map[string]map[string]float64{
				MiniMaxH3PriceFamily: {"480p": 0.01, "768p": 0.02, "1080p": 0.05, MiniMaxH3PerSecond: 0.03},
			},
		}
		p := plazaMiniMaxH3DisplayPricing(g)
		require.NotNil(t, p)
		require.Equal(t, BillingModeVideo, p.BillingMode)
		require.NotNil(t, p.PerRequestPrice)
		require.InDelta(t, 0.03, *p.PerRequestPrice, 1e-9)
		require.Len(t, p.Intervals, 3)
		require.Equal(t, "480p", p.Intervals[0].TierLabel)
		require.Equal(t, "768p", p.Intervals[1].TierLabel)
		require.Equal(t, "1080p", p.Intervals[2].TierLabel)
	})

	t.Run("model plaza respects flat per_request precedence over resolution tiers", func(t *testing.T) {
		g := &Group{
			VideoModelPrices: map[string]map[string]float64{
				MiniMaxH3PriceFamily: {MiniMaxH3PerRequest: 0.50, "768p": 0.02, "request_5s": 0.25},
			},
		}
		p := plazaMiniMaxH3DisplayPricing(g)
		require.NotNil(t, p)
		require.Equal(t, BillingModePerRequest, p.BillingMode)
		require.NotNil(t, p.PerRequestPrice)
		require.InDelta(t, 0.50, *p.PerRequestPrice, 1e-9)
		require.Len(t, p.Intervals, 1)
		require.Equal(t, "5s", p.Intervals[0].TierLabel)
	})
}

func TestCodeRabbitPricingSuiteRegressions(t *testing.T) {
	t.Run("deeply nested JSON video payload rejected cleanly without recursion overflow", func(t *testing.T) {
		deep := strings.Repeat("[", 2000) + `{"url":"https://vid.example/a.mp4"}` + strings.Repeat("]", 2000)
		mmBody := []byte(`{"model":"MiniMax-H3","prompt":"a","reference_videos":` + deep + `}`)
		_, err := ParseMiniMaxH3Request(mmBody)
		require.ErrorContains(t, err, "maximum depth")

		seedBody := []byte(`{"model":"doubao-seedance-1-0","content":[{"type":"reference","video_url":` + deep + `}]}`)
		_, err = ParseSeedanceRequest(seedBody)
		require.ErrorContains(t, err, "maximum depth")

		grokBody := []byte(`{"model":"grok-imagine-video","video_url":` + deep + `}`)
		grokInfo := ParseGrokMediaRequest("application/json", grokBody)
		require.ErrorContains(t, grokInfo.ParseErr, "maximum depth")
	})

	t.Run("oversized multipart reference field rejected instead of truncated", func(t *testing.T) {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		require.NoError(t, mw.WriteField("model", "MiniMax-H3"))
		require.NoError(t, mw.WriteField("prompt", "waves"))
		require.NoError(t, mw.WriteField("input_reference", strings.Repeat("a", miniMaxH3MaxMultipartMetadataBytes+64)))
		require.NoError(t, mw.Close())

		_, err := ParseMiniMaxH3RequestWithContentType(mw.FormDataContentType(), buf.Bytes())
		require.ErrorContains(t, err, "is invalid or too large")
	})

	t.Run("grok status usage.input_seconds preserved including explicit zero", func(t *testing.T) {
		body := []byte(`{"status":"done","video":{"url":"https://vidgen.x.ai/out.mp4","duration":6},"usage":{"input_seconds":0}}`)
		meta := grokMediaUsageFromResponse(GrokMediaEndpointVideoStatus, GrokMediaRequestInfo{}, body)
		require.Equal(t, 1, meta.VideoCount)
		require.NotNil(t, meta.VideoInputSeconds)
		require.Zero(t, *meta.VideoInputSeconds)
	})

	t.Run("content-triggered MiniMax-H3 settlement fetches status usage.input_seconds instead of reserve", func(t *testing.T) {
		svc, repo, input, _ := newMediaBillingServiceTest(t)
		input.Account.Platform = PlatformMiniMax
		input.APIKey.Group.Platform = PlatformMiniMax
		input.APIKey.Group.VideoRateIndependent = true
		input.APIKey.Group.VideoRateMultiplier = 1.0
		input.APIKey.Group.VideoModelPrices = map[string]map[string]float64{
			MiniMaxH3PriceFamily: {"768p": 0.02},
		}
		reserve10 := 10
		ch := Channel{
			ID: 701, Name: "h3-content-status", Status: StatusActive, GroupIDs: []int64{input.APIKey.Group.ID},
			ModelPricing: []ChannelModelPricing{{
				Platform:    PlatformMiniMax,
				Models:      []string{"minimax-h3"},
				BillingMode: BillingModeVideo,
				VideoPricing: &ChannelVideoPricing{
					InputVideoPrices:         map[string]float64{"768p": 0.03},
					InputVideoReserveSeconds: &reserve10,
				},
			}},
		}
		chSvc := NewChannelService(&mockChannelRepository{
			listAllFn: func(context.Context) ([]Channel, error) { return []Channel{ch}, nil },
			getGroupPlatformsFn: func(context.Context, []int64) (map[int64]string, error) {
				return map[int64]string{input.APIKey.Group.ID: PlatformMiniMax}, nil
			},
		}, nil, nil, nil, nil)
		svc.channelService = chSvc
		svc.resolver = NewModelPricingResolver(chSvc, svc.billingService)

		h3Acc := miniMaxH3TestAccount()
		h3Acc.ID = input.Account.ID
		svc.accountRepo = mediaAccountRepo{account: h3Acc}
		upstream := &httpUpstreamRecorder{responses: []*http.Response{{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id":"task-content-first","object":"video","status":"completed","usage":{"input_seconds":14}}`)),
		}}}
		svc.httpUpstream = upstream

		quote := 0.10 // 5s * 0.02
		input.Result = &OpenAIForwardResult{Model: "MiniMax-H3", BillingModel: "MiniMax-H3", UpstreamModel: "MiniMax-H3"}
		pending := GrokVideoPendingBilling{
			Provider:             VideoProviderMiniMaxH3,
			MiniMaxH3BaseCost:    &quote,
			GroupID:              input.APIKey.Group.ID,
			BindingGroupID:       9,
			Model:                "MiniMax-H3",
			BillingModel:         "MiniMax-H3",
			UpstreamModel:        "MiniMax-H3",
			VideoResolution:      "768p",
			VideoDurationSeconds: 5,
			HasInputVideo:        true,
			CreatedAt:            time.Now().Format(time.RFC3339Nano),
		}
		ctx := context.Background()
		job, err := svc.CreateGrokVideoBillingJob(ctx, input, pending)
		require.NoError(t, err)
		// Reserve: 0.10 + 10*0.03 = 0.40
		require.InDelta(t, 0.40, job.ReservedAmount, 1e-8)
		require.NoError(t, svc.SubmitGrokVideoBillingJob(ctx, job, MiniMaxH3TaskKey("task-content-first"), pending))

		stored, err := repo.GetMediaBillingJob(ctx, 42, 71, MiniMaxH3TaskKey("task-content-first"))
		require.NoError(t, err)
		// Simulate content-first settlement (VideoStatus="", VideoInputSeconds=nil) with active before-publish hook to prove non-recursion.
		settleCtx := ContextWithGrokMediaBeforePublish(ctx, func(context.Context, *OpenAIForwardResult) error {
			t.Fatal("before-publish hook must not recurse during status lookup")
			return nil
		})
		require.NoError(t, svc.SettleGrokVideoBillingJob(settleCtx, stored, &OpenAIForwardResult{VideoCount: 1}))
		require.Len(t, upstream.requests, 1, "content-first settlement must fetch status endpoint once")
		done, err := repo.GetMediaBillingJobByID(ctx, job.ID)
		require.NoError(t, err)
		// Settle at 14s (NOT reserve 10s): 0.10 + 14*0.03 = 0.52
		require.InDelta(t, 0.52, done.Intent.Usage.ActualCost, 1e-8)
		require.InDelta(t, 100.0-0.52, repo.balance, 1e-8)
	})

	t.Run("legacy MiniMax-H3 channel TimePricing without input add-ons keeps 1x output cost", func(t *testing.T) {
		shanghai := time.FixedZone("Asia/Shanghai", 8*3600)
		peakTime := time.Date(2026, 12, 30, 10, 0, 0, 0, shanghai)
		svc, _, input, _ := newMediaBillingServiceTest(t)
		input.Account.Platform = PlatformMiniMax
		input.APIKey.Group.Platform = PlatformMiniMax
		input.APIKey.Group.VideoRateIndependent = true
		input.APIKey.Group.VideoRateMultiplier = 1.0
		input.APIKey.Group.VideoModelPrices = map[string]map[string]float64{
			MiniMaxH3PriceFamily: {"768p": 0.02},
		}
		perSec := 0.02
		ch := Channel{
			ID: 702, Name: "legacy-h3-time", Status: StatusActive, GroupIDs: []int64{input.APIKey.Group.ID},
			ModelPricing: []ChannelModelPricing{{
				Platform:        PlatformMiniMax,
				Models:          []string{"minimax-h3"},
				BillingMode:     BillingModeVideo,
				PerRequestPrice: &perSec,
				VideoPricing:    &ChannelVideoPricing{Unit: ChannelVideoUnitPerSecond}, // no InputImagePrice / InputVideoPrices
				TimePricing: &ChannelTimePricing{
					Timezone: "Asia/Shanghai",
					Periods:  []ChannelTimePricingPeriod{{StartTime: "09:00", EndTime: "12:00", Multiplier: 2.0}},
				},
			}},
		}
		chSvc := NewChannelService(&mockChannelRepository{
			listAllFn: func(context.Context) ([]Channel, error) { return []Channel{ch}, nil },
			getGroupPlatformsFn: func(context.Context, []int64) (map[int64]string, error) {
				return map[int64]string{input.APIKey.Group.ID: PlatformMiniMax}, nil
			},
		}, nil, nil, nil, nil)
		svc.channelService = chSvc
		svc.resolver = NewModelPricingResolver(chSvc, svc.billingService)
		input.PricingAt = peakTime
		input.Result = &OpenAIForwardResult{Model: "MiniMax-H3", BillingModel: "MiniMax-H3", UpstreamModel: "MiniMax-H3"}

		quote := 0.10
		pending := GrokVideoPendingBilling{
			Provider:             VideoProviderMiniMaxH3,
			MiniMaxH3BaseCost:    &quote,
			GroupID:              input.APIKey.Group.ID,
			BindingGroupID:       9,
			Model:                "MiniMax-H3",
			BillingModel:         "MiniMax-H3",
			UpstreamModel:        "MiniMax-H3",
			VideoResolution:      "768p",
			VideoDurationSeconds: 5,
			CreatedAt:            time.Now().Format(time.RFC3339Nano),
		}
		job, err := svc.CreateGrokVideoBillingJob(context.Background(), input, pending)
		require.NoError(t, err)
		require.InDelta(t, 0.10, job.ReservedAmount, 1e-8, "legacy MiniMax-H3 card without add-ons must stay 1.0x")

		// Non-durable calculation also stays 1.0x.
		liveCost := svc.calculateOpenAIVideoCostAt(context.Background(), "MiniMax-H3", input.APIKey, &OpenAIForwardResult{
			VideoCount:        1,
			VideoProvider:     VideoProviderMiniMaxH3,
			MiniMaxH3BaseCost: &quote,
		}, 1.0, peakTime)
		require.InDelta(t, 0.10, liveCost.ActualCost, 1e-8)
	})

	t.Run("addon-only BillingModeVideo card allowed for MiniMax/Grok and rejected for OpenAI/Seedance", func(t *testing.T) {
		imgPrice := 0.05
		mmCard := ChannelModelPricing{
			Platform:     PlatformMiniMax,
			Models:       []string{"minimax-h3"},
			BillingMode:  BillingModeVideo,
			VideoPricing: &ChannelVideoPricing{InputImagePrice: &imgPrice},
		}
		require.NoError(t, checkBillingModeRequirements(mmCard))

		grokCard := ChannelModelPricing{
			Platform:     PlatformComposite,
			Models:       []string{"grok-imagine-video"},
			BillingMode:  BillingModeVideo,
			VideoPricing: &ChannelVideoPricing{InputImagePrice: &imgPrice},
		}
		require.NoError(t, checkBillingModeRequirements(grokCard))

		seedanceCard := ChannelModelPricing{
			Platform:     PlatformOpenAI,
			Models:       []string{"doubao-seedance-1-0"},
			BillingMode:  BillingModeVideo,
			VideoPricing: &ChannelVideoPricing{InputImagePrice: &imgPrice},
		}
		require.Error(t, checkBillingModeRequirements(seedanceCard))
	})
}
