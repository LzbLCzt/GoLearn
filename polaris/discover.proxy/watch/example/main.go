/**
 * Tencent is pleased to support the open source community by making Polaris available.
 *
 * Copyright (C) 2019 THL A29 Limited, a Tencent company. All rights reserved.
 *
 * Licensed under the BSD 3-Clause License (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 * https://opensource.org/licenses/BSD-3-Clause
 *
 * Unless required by applicable law or agreed to in writing, software distributed
 * under the License is distributed on an "AS IS" BASIS, WITHOUT WARRANTIES OR
 * CONDITIONS OF ANY KIND, either express or implied. See the License for the
 * specific language governing permissions and limitations under the License.
 */

// Package main 提供 discover.proxy V2 Watch 接口的最小化调用示例。
// 通过命令行参数 -addr 指定 discover-proxy 服务地址，发起 INSTANCE 类型的监听请求并持续打印推送。
package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"time"

	"GoLearn/polaris/discover.proxy/watch"

	apiV2Model "git.woa.com/polaris/polaris-server-api/api/v2/model"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func main() {
	var (
		serverAddr  string
		namespace   string
		serviceName string
		timeout     uint
	)
	flag.StringVar(&serverAddr, "addr", "",
		"discover-proxy gRPC 服务地址，格式 host:port（必填）")
	flag.StringVar(&namespace, "namespace", "Polaris", "北极星命名空间")
	flag.StringVar(&serviceName, "service", "", "北极星服务名（必填）")
	flag.UintVar(&timeout, "timeout", 0, "服务端监听秒数，0 表示由服务端决定")
	flag.Parse()

	if serverAddr == "" || serviceName == "" {
		flag.Usage()
		log.Fatalf("addr 和 service 参数必填")
	}

	client, err := watch.NewWatchClient(serverAddr)
	if err != nil {
		log.Fatalf("连接 %s 失败: %v", serverAddr, err)
	}
	defer client.Close()

	fmt.Printf("已连接 %s, 目标: %s/%s, 类型: INSTANCE, timeout: %d\n",
		serverAddr, namespace, serviceName, timeout)

	if err := client.Watch(&watch.WatchRequest{
		Type:        apiV2Model.WatchReq_INSTANCE,
		Namespace:   namespace,
		ServiceName: serviceName,
		Timeout:     uint32(timeout),
	}); err != nil {
		log.Fatalf("Watch 请求发送失败: %v", err)
	}

	for {
		resp, err := client.Recv()
		if isStreamClosed(err) {
			fmt.Printf("服务端已关闭流（监听超时）: %v, 退出\n", err)
			return
		}
		if err != nil {
			log.Fatalf("接收推送失败: %v", err)
		}
		printResponse(resp)
		revision := resp.GetService().GetRevision()
		if err := client.Watch(&watch.WatchRequest{
			Type:        apiV2Model.WatchReq_INSTANCE,
			Namespace:   namespace,
			ServiceName: serviceName,
			Timeout:     uint32(timeout),
			Revision:    revision,
		}); err != nil {
			log.Fatalf("Watch 请求发送失败: %v", err)
		}
	}
}

// isStreamClosed 判断错误是否代表流已正常结束。
// 服务端监听超时后可能直接断开连接，此时返回 Unavailable/Canceled 而非 io.EOF。
func isStreamClosed(err error) bool {
	if err == nil {
		return false
	}
	if err == io.EOF {
		return true
	}
	st, ok := status.FromError(err)
	if !ok {
		return false
	}
	return st.Code() == codes.Unavailable || st.Code() == codes.Canceled
}

// printResponse 打印一次 Watch 推送内容。
func printResponse(resp *apiV2Model.WatchRsp) {
	fmt.Printf("当前时间: %s, Watch 推送: code=%d, info=%s, type=%s, revision=%s, 实例数=%d\n",
		time.Now().Format("15:04:05.000"),
		resp.GetCode(),
		resp.GetInfo(),
		resp.GetType(),
		resp.GetService().GetRevision(),
		len(resp.GetInstances()))
	for i, ins := range resp.GetInstances() {
		fmt.Printf("  [%d] host=%s port=%d weight=%d healthy=%v\n",
			i,
			ins.GetHost(),
			ins.GetPort(),
			ins.GetWeight(),
			ins.GetHealthy())
	}
	fmt.Println("")
}
