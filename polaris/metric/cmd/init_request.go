// Tencent is pleased to support the open source community by making Polaris available.
//
// Copyright (C) 2026 THL A29 Limited, a Tencent company. All rights reserved.
//
// Licensed under the BSD 3-Clause License (the "License");
// you may not use this file except in compliance with the License.

package main

import (
	rlimitV2 "git.woa.com/polaris/polaris-server-api/api/metric/v2"
)

// QuotaTotalParam 对应 Java SyncRequestBuilder#buildQuotaTotals 中单个时间粒度的配额配置，
// 即限流规则里某个 duration 的阈值信息。
type QuotaTotalParam struct {
	// DurationSecond 配额生效的时间周期，单位秒
	DurationSecond uint32
	// MaxAmount 该时间周期内的最大配额数
	MaxAmount uint32
}

// InitRequestParam 封装构造限流初始化请求所需的全部参数，
// 字段与 Java doRemoteInit/buildInitRequest 中请求体携带的参数一一对应。
type InitRequestParam struct {
	// ClientID 客户端唯一标识，对应 RemoteSyncTask 中的 window.getWindowSet().getClientId()
	ClientID string
	// Namespace 限流目标所属命名空间，对应 window.getSvcKey().getNamespace()
	Namespace string
	// Service 限流目标所属服务名，对应 window.getSvcKey().getService()
	Service string
	// Labels 限流目标的自定义标签，对应 window.getLabels()
	Labels string
	// QuotaMode 配额阈值模式，对应 window.getRule().getAmountModeValue()
	QuotaMode rlimitV2.QuotaMode
	// Totals 限流规则配置的各时间粒度配额，对应 window.getAllocatingBucket().getAmountInfo()
	Totals []QuotaTotalParam
}

// BuildRateLimitInitRequest 按照 Java doRemoteInit/buildInitRequest 的请求体构造逻辑，
// 组装限流初始化请求：RateLimitRequest{Cmd: INIT, RateLimitInitRequest: {ClientId, Target, Totals}}。
func BuildRateLimitInitRequest(param InitRequestParam) *rlimitV2.RateLimitRequest {
	initRequest := &rlimitV2.RateLimitInitRequest{
		ClientId: param.ClientID,
		Target: &rlimitV2.LimitTarget{
			Namespace: param.Namespace,
			Service:   param.Service,
			Labels:    param.Labels,
		},
	}
	for _, total := range param.Totals {
		initRequest.Totals = append(initRequest.Totals, &rlimitV2.QuotaTotal{
			Mode:      param.QuotaMode,
			Duration:  total.DurationSecond,
			MaxAmount: total.MaxAmount,
		})
	}
	return &rlimitV2.RateLimitRequest{
		Cmd:                  rlimitV2.RateLimitCmd_INIT,
		RateLimitInitRequest: initRequest,
	}
}
