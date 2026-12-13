package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOfficialSpeechDefaults(t *testing.T) {
	svc := &BillingService{}
	require.Equal(t, 15.0, svc.CalculateAudioCost("tts", 1, nil, 1).ActualCost, "existing xAI TTS must not change")
	require.Equal(t, 0.10, svc.CalculateAudioCost("stt", 1, nil, 1).ActualCost, "existing xAI STT must not change")
	require.Equal(t, 1.5, defaultOCRPricePer1kPages)
	require.Equal(t, 300.0, defaultDeepSeekTTSPricePerMillionChars)
	require.Equal(t, 0.78, defaultDeepSeekASRPricePerHour)
	require.Equal(t, 5.0, defaultSearchPricePer1k)
}
