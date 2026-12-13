package service

import "net/http"

// doOpenAIUpstream executes an OpenAI-family upstream HTTP request with
// wait-limit / stream-silence protection and ops header capture.
func (s *OpenAIGatewayService) doOpenAIUpstream(request *http.Request, proxyURL string, account *Account) (*http.Response, error) {
	if limit := openAIUpstreamWaitLimitFor(request, account); limit > 0 {
		var onSilence func()
		if request.ContentLength > deepSeekLargeRequestBytes {
			requestCtx := request.Context()
			onSilence = func() { recordOpenAIStreamSilenceLimit(requestCtx, account) }
		}
		return doWithUpstreamWaitLimit(request, limit, func(req *http.Request) (*http.Response, error) {
			return s.doOpenAIUpstreamOnce(req, proxyURL, account)
		}, onSilence)
	}
	return s.doOpenAIUpstreamOnce(request, proxyURL, account)
}

func (s *OpenAIGatewayService) doOpenAIUpstreamOnce(request *http.Request, proxyURL string, account *Account) (*http.Response, error) {
	request = applySelfOperatedAccountOutboundGuard(request, account)
	logGrokUpstreamHTTPDump(request, proxyURL, account)
	// Compress only what goes over the wire, after every step that reads or
	// rewrites the body has run.
	if err := applyCodexRequestCompression(request, account); err != nil {
		return nil, err
	}
	response, err := s.httpUpstream.Do(request, proxyURL, account.ID, account.Concurrency)
	captureOpsHeadersFromRequest(request, response)
	releaseUpstreamRequestPayload(request, response)
	return response, err
}

// captureOpsHeadersFromRequest 把一次上游调用的出站请求头与回程响应头写进
// 错误记录用的头快照。取不到 gin.Context（非 HTTP 请求链路）时静默跳过。
func captureOpsHeadersFromRequest(request *http.Request, response *http.Response) {
	if request == nil {
		return
	}
	CaptureOpsUpstreamHeaders(request.Context(), request, response)
	// A hosted-search round needs the real HTTP outcome of each send, before any
	// error mapping, to tell an upstream rejection from a broken connection.
	observeDeepSeekHostedUpstreamResponse(request, response)
}

// doOpenAIAccountTestUpstream executes an OpenAI-family account test request.
func (s *AccountTestService) doOpenAIAccountTestUpstream(
	request *http.Request,
	proxyURL string,
	account *Account,
	useTLSFallback bool,
) (*http.Response, error) {
	request = s.guardTestOutboundRequest(request, account)
	if useTLSFallback {
		return s.httpUpstream.DoWithTLS(
			request,
			proxyURL,
			account.ID,
			account.Concurrency,
			s.tlsFPProfileService.ResolveTLSProfile(account),
		)
	}
	return s.httpUpstream.Do(request, proxyURL, account.ID, account.Concurrency)
}
