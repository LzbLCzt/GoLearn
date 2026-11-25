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

// Package watch 提供 PolarisGRPC V2 Watch 接口的简易调用示例实现。
// 服务端对应 api.v2.grpc.PolarisGRPC.Watch（双向流：客户端发 WatchReq，服务端持续推送 WatchRsp）。
package watch

import (
	"context"
	"errors"

	grpcpb "git.woa.com/polaris/polaris-server-api/api/v2/grpc"
	apiV2Model "git.woa.com/polaris/polaris-server-api/api/v2/model"
	"google.golang.org/grpc"
)

// 默认命名空间，与服务端保持一致。
const defaultNamespace = "Polaris"

// WatchRequest 是 Watch 请求的业务入参，屏蔽底层 proto 字段的构造细节。
type WatchRequest struct {
	// Type 监听类型，例如 apiV2Model.WatchReq_INSTANCE。
	Type apiV2Model.WatchReq_WatchTReqType
	// Namespace 命名空间，为空时使用 defaultNamespace。
	Namespace string
	// ServiceName 服务名，不可为空。
	ServiceName string
	// Revision 服务版本号，首次监听可传空。
	Revision string
	// Timeout 服务端监听秒数，传 0 时不设置（由服务端默认策略决定）。
	Timeout uint32
}

// WatchClient 封装与 discover-proxy 之间的一条 V2 Watch 双向流连接。
type WatchClient struct {
	conn   *grpc.ClientConn
	stream grpcpb.PolarisGRPC_WatchClient
}

// NewWatchClient 拨号指定地址并建立 Watch 流连接。
// address 格式为 host:port，例如 "9.141.112.135:8081"。
func NewWatchClient(address string) (*WatchClient, error) {
	conn, err := grpc.Dial(address, grpc.WithInsecure())
	if err != nil {
		return nil, err
	}
	stream, err := grpcpb.NewPolarisGRPCClient(conn).Watch(context.Background())
	if err != nil {
		conn.Close()
		return nil, err
	}
	return &WatchClient{conn: conn, stream: stream}, nil
}

// Watch 发送一次监听请求，随后需要循环调用 Recv 接收推送。
func (c *WatchClient) Watch(req *WatchRequest) error {
	if req == nil {
		return errors.New("watch request is nil")
	}
	if req.ServiceName == "" {
		return errors.New("service name is required")
	}
	namespace := req.Namespace
	if namespace == "" {
		namespace = defaultNamespace
	}

	request := &apiV2Model.WatchReq{
		Type:    req.Type,
		Timeout: req.Timeout,
		Service: &apiV2Model.Service{
			Namespace: namespace,
			Name:      req.ServiceName,
			Revision:  req.Revision,
		},
	}
	return c.stream.Send(request)
}

// Recv 阻塞接收一次服务端推送，服务端超时关流时返回 io.EOF。
func (c *WatchClient) Recv() (*apiV2Model.WatchRsp, error) {
	return c.stream.Recv()
}

// Stream 返回底层的 Watch 流，便于自定义收发循环。
func (c *WatchClient) Stream() grpcpb.PolarisGRPC_WatchClient {
	return c.stream
}

// Close 关闭底层连接，释放资源。
func (c *WatchClient) Close() error {
	return c.conn.Close()
}
