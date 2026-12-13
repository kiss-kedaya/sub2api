package service

import "strings"

// 请求体里切出来的短字符串（模型名、reasoning effort、prompt_cache_key……）大多是零拷贝子串，
// 指针指向请求体本身。这些字符串一旦被放进「活得比请求久」的对象——计费任务队列、usage_logs
// 批量写入队列、结果对象——一个 20 字节的模型名就会把整份请求体（可达数 MB）钉在内存里，直到
// 队列被消费完。计费库一变慢，队列里排着几千份已经结束的请求体，这是进程内存涨到
// GOMEMLIMIT 的主要放大器。
//
// 本文件直接按字段逐一 strings.Clone，避免热路径反射开销，同时通过单测里的反射守卫确保
// 新增导出的 string / *string / []string 字段不会被遗漏。

func cloneNonEmptyString(s string) string {
	if len(s) == 0 {
		return s
	}
	return strings.Clone(s)
}

func cloneDetachedStringPtr(p *string) *string {
	if p == nil {
		return nil
	}
	cp := strings.Clone(*p)
	return &cp
}

func cloneDetachedStringSlice(src []string) []string {
	if src == nil {
		return nil
	}
	cp := make([]string, len(src))
	for i, s := range src {
		cp[i] = strings.Clone(s)
	}
	return cp
}

// DetachRequestStrings 复制结果里所有字符串字段，使其不再引用请求体。
func (r *ForwardResult) DetachRequestStrings() {
	if r == nil {
		return
	}
	r.RequestID = cloneNonEmptyString(r.RequestID)
	r.ResponseMsgID = cloneNonEmptyString(r.ResponseMsgID)
	r.Model = cloneNonEmptyString(r.Model)
	r.UpstreamModel = cloneNonEmptyString(r.UpstreamModel)
	r.UpstreamResponseModel = cloneNonEmptyString(r.UpstreamResponseModel)
	r.UpstreamResponseServiceTier = cloneNonEmptyString(r.UpstreamResponseServiceTier)
	r.ReasoningEffort = cloneDetachedStringPtr(r.ReasoningEffort)
	r.RequestedReasoningEffort = cloneDetachedStringPtr(r.RequestedReasoningEffort)
	r.ServiceTier = cloneDetachedStringPtr(r.ServiceTier)
	r.ImageSize = cloneNonEmptyString(r.ImageSize)
	r.ImageInputSize = cloneNonEmptyString(r.ImageInputSize)
	r.ImageOutputSize = cloneNonEmptyString(r.ImageOutputSize)
	r.ImageOutputSizes = cloneDetachedStringSlice(r.ImageOutputSizes)
	r.ImageSizeSource = cloneNonEmptyString(r.ImageSizeSource)
}

// DetachRequestStrings 复制结果里所有字符串字段，使其不再引用请求体。
func (r *OpenAIForwardResult) DetachRequestStrings() {
	if r == nil {
		return
	}
	r.VideoStatus = cloneNonEmptyString(r.VideoStatus)
	r.RequestID = cloneNonEmptyString(r.RequestID)
	r.ResponseID = cloneNonEmptyString(r.ResponseID)
	r.ResponseMsgID = cloneNonEmptyString(r.ResponseMsgID)
	r.Model = cloneNonEmptyString(r.Model)
	r.BillingModel = cloneNonEmptyString(r.BillingModel)
	r.UpstreamModel = cloneNonEmptyString(r.UpstreamModel)
	r.UpstreamResponseModel = cloneNonEmptyString(r.UpstreamResponseModel)
	r.UpstreamResponseServiceTier = cloneNonEmptyString(r.UpstreamResponseServiceTier)
	r.UpstreamEndpoint = cloneNonEmptyString(r.UpstreamEndpoint)
	r.ServiceTier = cloneDetachedStringPtr(r.ServiceTier)
	r.ReasoningEffort = cloneDetachedStringPtr(r.ReasoningEffort)
	r.RequestedReasoningEffort = cloneDetachedStringPtr(r.RequestedReasoningEffort)
	r.UpstreamTerminalEvent = cloneNonEmptyString(r.UpstreamTerminalEvent)
	r.ImageSize = cloneNonEmptyString(r.ImageSize)
	r.ImageInputSize = cloneNonEmptyString(r.ImageInputSize)
	r.ImageOutputSize = cloneNonEmptyString(r.ImageOutputSize)
	r.ImageOutputSizes = cloneDetachedStringSlice(r.ImageOutputSizes)
	r.ImageSizeSource = cloneNonEmptyString(r.ImageSizeSource)
	r.VideoProvider = cloneNonEmptyString(r.VideoProvider)
	r.VideoResolution = cloneNonEmptyString(r.VideoResolution)
}

// Detached 返回字符串字段都已复制的副本。
func (f ChannelUsageFields) Detached() ChannelUsageFields {
	f.OriginalModel = cloneNonEmptyString(f.OriginalModel)
	f.ChannelMappedModel = cloneNonEmptyString(f.ChannelMappedModel)
	f.BillingModelSource = cloneNonEmptyString(f.BillingModelSource)
	f.ModelMappingChain = cloneNonEmptyString(f.ModelMappingChain)
	return f
}
