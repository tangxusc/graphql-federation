package filter

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/envoyproxy/envoy/contrib/golang/common/go/api"
	"github.com/wundergraph/graphql-go-tools/execution/engine"
	"github.com/wundergraph/graphql-go-tools/execution/graphql"
	"github.com/wundergraph/graphql-go-tools/v2/pkg/engine/resolve"
)

// TCPFilterName TCP filter 的名称
const TCPFilterName = "graphql-federation-tcp"

// WebSocket 帧相关常量 (RFC 6455)
const (
	wsMinFrameHeaderSize = 2  // 最小帧头大小（无扩展长度）
	wsMaxFrameHeaderSize = 14 // 最大帧头大小（包含 8 字节扩展长度 + 4 字节掩码）
	wsMaskingKeySize     = 4  // 掩码密钥大小
)

// WebSocket 操作码 (RFC 6455)
const (
	wsOpcodeContinuation = 0x0
	wsOpcodeText         = 0x1
	wsOpcodeBinary       = 0x2
	wsOpcodeClose        = 0x8
	wsOpcodePing         = 0x9
	wsOpcodePong         = 0xA
)

// WebSocketFrame WebSocket 帧结构
type WebSocketFrame struct {
	FIN     bool    // 是否为最后一帧
	RSV     [3]bool // 保留位
	Opcode  byte    // 操作码
	Masked  bool    // 是否掩码
	Length  uint64  // 负载长度
	MaskKey []byte  // 掩码密钥（4 字节）
	Payload []byte  // 负载数据
}

// SubscriptionContext 订阅上下文，用于管理订阅连接
type SubscriptionContext struct {
	SubscriptionID string             // 订阅ID（从请求中提取或生成）
	ConnectionID   string             // 连接ID
	Request        *graphql.Request   // GraphQL 请求
	CancelFunc     context.CancelFunc // 取消函数
	CreatedAt      time.Time          // 创建时间
	IsActive       bool               // 是否活跃
}

// GraphqlFederationTCPFilter TCP 级别的 GraphQL Federation Filter
type GraphqlFederationTCPFilter struct {
	callbacks           api.ConnectionCallback
	config              *tcpFilterConfig
	buffer              []byte                          // 用于缓冲 TCP 数据
	isWebSocket         bool                            // 是否为 WebSocket 连接
	connectionID        string                          // 连接唯一标识
	activeSubscriptions map[string]*SubscriptionContext // 订阅ID -> 订阅上下文
	subscriptionMutex   sync.RWMutex                    // 保护并发访问
}

// OnNewConnection 当新的 TCP 连接建立时调用
func (f *GraphqlFederationTCPFilter) OnNewConnection() api.FilterStatus {
	// 生成连接唯一标识
	f.connectionID = fmt.Sprintf("conn_%d", time.Now().UnixNano())
	api.LogDebugf("[graphql-federation-tcp] 新的 TCP 连接建立, ConnectionID: %s", f.connectionID)
	// 初始化订阅映射
	if f.activeSubscriptions == nil {
		f.activeSubscriptions = make(map[string]*SubscriptionContext)
	}
	return api.NetworkFilterContinue
}

// OnData 当接收到下游数据时调用
// buffer: 接收到的数据（字节数组）
// endOfStream: 是否为数据流的最后一段
func (f *GraphqlFederationTCPFilter) OnData(buffer []byte, endOfStream bool) api.FilterStatus {
	api.LogDebugf("[graphql-federation-tcp] 接收到 TCP 数据, 长度: %d, endOfStream: %v", len(buffer), endOfStream)

	// 合并缓冲的数据和当前数据
	f.buffer = append(f.buffer, buffer...)

	// 检测是否为 WebSocket 帧格式
	if f.isWebSocketFrame(f.buffer) {
		f.isWebSocket = true
		return f.processWebSocketFrames()
	}

	// 如果不是 WebSocket，按原有逻辑处理
	// 对于非 WebSocket 连接，如果 endOfStream 为 false，继续缓冲
	if !endOfStream {
		return api.NetworkFilterStopIteration
	}

	// endOfStream 为 true，处理完整数据
	allData := f.buffer
	f.buffer = f.buffer[:0] // 清空缓冲区

	// 尝试解析为 GraphQL 请求
	if f.config != nil {
		return f.processGraphQLRequest(allData)
	}

	// 如果不需要处理，直接透传
	return api.NetworkFilterContinue
}

// OnWrite 当向上游写入数据时调用
func (f *GraphqlFederationTCPFilter) OnWrite(buffer []byte, endOfStream bool) api.FilterStatus {
	api.LogDebugf("[graphql-federation-tcp] 向上游写入数据, 长度: %d, endOfStream: %v", len(buffer), endOfStream)
	// 可以在这里修改响应数据
	return api.NetworkFilterContinue
}

// OnEvent 处理连接事件
func (f *GraphqlFederationTCPFilter) OnEvent(event api.ConnectionEvent) {
	api.LogDebugf("[graphql-federation-tcp] 连接事件: %v, ConnectionID: %s", event, f.connectionID)
	// 可以在这里处理连接事件，如连接关闭等
	if event == api.RemoteClose || event == api.LocalClose {
		// 清理该连接的所有订阅
		f.cleanupSubscriptionsForConnection()
		// 清理资源
		f.buffer = nil
		api.LogDebugf("[graphql-federation-tcp] 连接关闭，已清理所有订阅资源, ConnectionID: %s", f.connectionID)
	}
}

// isSubscriptionRequest 检测是否为订阅请求
func (f *GraphqlFederationTCPFilter) isSubscriptionRequest(query string) bool {
	if query == "" {
		return false
	}
	// 移除空白字符后检查是否包含 subscription 关键字
	normalizedQuery := strings.ToLower(strings.TrimSpace(query))
	// 检查是否以 subscription 开头（忽略注释和空白）
	lines := strings.Split(normalizedQuery, "\n")
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		// 跳过注释
		if strings.HasPrefix(trimmed, "#") {
			continue
		}
		// 检查是否包含 subscription 关键字
		if strings.Contains(trimmed, "subscription") {
			// 进一步验证：确保是有效的 subscription 声明
			if strings.HasPrefix(trimmed, "subscription") ||
				strings.Contains(trimmed, "subscription{") ||
				strings.Contains(trimmed, "subscription ") {
				return true
			}
		}
	}
	return false
}

// generateSubscriptionID 生成订阅ID
func (f *GraphqlFederationTCPFilter) generateSubscriptionID(request *graphql.Request) string {
	// 尝试从请求的原始数据中提取ID（GraphQL over WebSocket 协议可能包含 id 字段）
	// 注意：graphql.Request 可能不直接包含 Extensions，我们需要从原始 JSON 中解析
	// 如果没有提供ID，生成一个
	return fmt.Sprintf("sub_%s_%d", f.connectionID, time.Now().UnixNano())
}

// extractSubscriptionIDFromData 从原始数据中提取订阅ID（如果存在）
func (f *GraphqlFederationTCPFilter) extractSubscriptionIDFromData(data []byte) string {
	var rawRequest map[string]interface{}
	if err := json.Unmarshal(data, &rawRequest); err == nil {
		if id, ok := rawRequest["id"].(string); ok && id != "" {
			return id
		}
	}
	return ""
}

// processGraphQLRequest 处理 GraphQL 请求
func (f *GraphqlFederationTCPFilter) processGraphQLRequest(data []byte) api.FilterStatus {
	// 尝试解析 JSON 格式的 GraphQL 请求
	var gqlRequest graphql.Request
	if err := json.Unmarshal(data, &gqlRequest); err != nil {
		api.LogDebugf("[graphql-federation-tcp] 无法解析为 GraphQL 请求: %v", err)
		// 如果不是 GraphQL 请求，直接透传
		return api.NetworkFilterContinue
	}

	// 检测是否为订阅请求
	isSubscription := f.isSubscriptionRequest(gqlRequest.Query)
	api.LogDebugf("[graphql-federation-tcp] 检测到 GraphQL 请求, 类型: %s, ConnectionID: %s",
		map[bool]string{true: "订阅", false: "查询"}[isSubscription], f.connectionID)

	if isSubscription {
		return f.processSubscriptionRequest(&gqlRequest, data)
	}

	// 处理普通查询/变更请求
	return f.processQueryRequest(&gqlRequest)
}

// processQueryRequest 处理普通查询/变更请求
func (f *GraphqlFederationTCPFilter) processQueryRequest(gqlRequest *graphql.Request) api.FilterStatus {
	// 执行 GraphQL 查询
	buf := bytes.NewBuffer(make([]byte, 0, 4096))
	var opts []engine.ExecutionOptions

	tracingOpts := resolve.TraceOptions{}
	tracingOpts.EnableAll()
	opts = append(opts, engine.WithRequestTraceOptions(tracingOpts))

	resultWriter := graphql.NewEngineResultWriterFromBuffer(buf)
	if err := executionEngine.Execute(context.TODO(), gqlRequest, &resultWriter, opts...); err != nil {
		api.LogErrorf("[graphql-federation-tcp] GraphQL 执行错误: %v", err)
		// 发送错误响应
		return f.sendErrorResponse(err)
	}

	// 发送成功响应
	return f.sendSuccessResponse(resultWriter.Bytes())
}

// processSubscriptionRequest 处理订阅请求
func (f *GraphqlFederationTCPFilter) processSubscriptionRequest(gqlRequest *graphql.Request, rawData []byte) api.FilterStatus {
	// 尝试从原始数据中提取订阅ID，如果没有则生成一个
	subscriptionID := f.extractSubscriptionIDFromData(rawData)
	if subscriptionID == "" {
		subscriptionID = f.generateSubscriptionID(gqlRequest)
	}
	api.LogDebugf("[graphql-federation-tcp] 处理订阅请求, SubscriptionID: %s, ConnectionID: %s",
		subscriptionID, f.connectionID)

	// 创建可取消的上下文
	ctx, cancelFunc := context.WithCancel(context.Background())

	// 创建订阅上下文
	subCtx := &SubscriptionContext{
		SubscriptionID: subscriptionID,
		ConnectionID:   f.connectionID,
		Request:        gqlRequest,
		CancelFunc:     cancelFunc,
		CreatedAt:      time.Now(),
		IsActive:       true,
	}

	// 注册订阅
	f.subscriptionMutex.Lock()
	f.activeSubscriptions[subscriptionID] = subCtx
	f.subscriptionMutex.Unlock()

	api.LogDebugf("[graphql-federation-tcp] 订阅已注册, SubscriptionID: %s, 当前活跃订阅数: %d",
		subscriptionID, len(f.activeSubscriptions))

	// 在 goroutine 中执行订阅（保持连接打开）
	go f.executeSubscription(ctx, subCtx)

	// 对于订阅请求，立即返回初始响应（确认订阅已建立）
	initialResponse := map[string]interface{}{
		"id":   subscriptionID,
		"type": "connection_ack",
	}
	responseData, err := json.Marshal(initialResponse)
	if err != nil {
		api.LogErrorf("[graphql-federation-tcp] 序列化订阅确认响应失败: %v", err)
		return f.sendErrorResponse(err)
	}

	// 发送订阅确认响应
	return f.sendSubscriptionResponse(responseData, false)
}

// executeSubscription 在后台执行订阅
func (f *GraphqlFederationTCPFilter) executeSubscription(ctx context.Context, subCtx *SubscriptionContext) {
	defer func() {
		// 清理订阅上下文
		f.subscriptionMutex.Lock()
		delete(f.activeSubscriptions, subCtx.SubscriptionID)
		f.subscriptionMutex.Unlock()
		api.LogDebugf("[graphql-federation-tcp] 订阅执行结束，已清理, SubscriptionID: %s", subCtx.SubscriptionID)
	}()

	api.LogDebugf("[graphql-federation-tcp] 开始执行订阅, SubscriptionID: %s", subCtx.SubscriptionID)

	// 执行 GraphQL 订阅
	var opts []engine.ExecutionOptions
	tracingOpts := resolve.TraceOptions{}
	tracingOpts.EnableAll()
	opts = append(opts, engine.WithRequestTraceOptions(tracingOpts))

	// 使用缓冲区来收集结果
	buf := bytes.NewBuffer(make([]byte, 0, 4096))
	resultWriter := graphql.NewEngineResultWriterFromBuffer(buf)

	// 执行订阅（这会阻塞直到订阅完成或取消）
	err := executionEngine.Execute(ctx, subCtx.Request, &resultWriter, opts...)

	if err != nil {
		if err == context.Canceled {
			api.LogDebugf("[graphql-federation-tcp] 订阅已取消, SubscriptionID: %s", subCtx.SubscriptionID)
		} else {
			api.LogErrorf("[graphql-federation-tcp] 订阅执行错误: %v, SubscriptionID: %s", err, subCtx.SubscriptionID)
			// 发送错误响应
			f.sendSubscriptionErrorResponse(subCtx.SubscriptionID, err)
		}
		return
	}

	// 发送订阅数据
	resultData := resultWriter.Bytes()
	if len(resultData) > 0 {
		f.sendSubscriptionDataResponse(subCtx.SubscriptionID, resultData)
	}
}

// sendSubscriptionResponse 发送订阅响应
func (f *GraphqlFederationTCPFilter) sendSubscriptionResponse(data []byte, isComplete bool) api.FilterStatus {
	// 如果是 WebSocket 连接，需要封装为 WebSocket 帧
	if f.isWebSocket {
		wsFrame := f.createWebSocketFrame(wsOpcodeText, data, isComplete)
		encodedFrame := f.encodeWebSocketFrame(wsFrame)
		f.callbacks.Write(encodedFrame, false) // WebSocket 长连接，不是最后的数据
		return api.NetworkFilterStopIteration
	}

	// 对于非 WebSocket 连接，订阅通常不支持，但我们可以发送初始响应
	f.callbacks.Write(data, !isComplete) // 如果未完成，不标记为最后的数据
	return api.NetworkFilterStopIteration
}

// sendSubscriptionDataResponse 发送订阅数据响应
func (f *GraphqlFederationTCPFilter) sendSubscriptionDataResponse(subscriptionID string, data []byte) {
	// 构造 GraphQL over WebSocket 协议格式的响应
	response := map[string]interface{}{
		"id":      subscriptionID,
		"type":    "data",
		"payload": json.RawMessage(data),
	}
	responseData, err := json.Marshal(response)
	if err != nil {
		api.LogErrorf("[graphql-federation-tcp] 序列化订阅数据响应失败: %v", err)
		return
	}
	f.sendSubscriptionResponse(responseData, false)
}

// sendSubscriptionErrorResponse 发送订阅错误响应
func (f *GraphqlFederationTCPFilter) sendSubscriptionErrorResponse(subscriptionID string, err error) {
	response := map[string]interface{}{
		"id":   subscriptionID,
		"type": "error",
		"payload": map[string]interface{}{
			"errors": []map[string]interface{}{
				{
					"message":    err.Error(),
					"extensions": map[string]interface{}{"code": "SUBSCRIPTION_ERROR"},
				},
			},
		},
	}
	responseData, marshalErr := json.Marshal(response)
	if marshalErr != nil {
		api.LogErrorf("[graphql-federation-tcp] 序列化订阅错误响应失败: %v", marshalErr)
		return
	}
	f.sendSubscriptionResponse(responseData, false)
}

// cleanupSubscriptionsForConnection 清理该连接的所有订阅
func (f *GraphqlFederationTCPFilter) cleanupSubscriptionsForConnection() {
	f.subscriptionMutex.Lock()
	defer f.subscriptionMutex.Unlock()

	var subscriptionsToCleanup []*SubscriptionContext
	for _, subCtx := range f.activeSubscriptions {
		if subCtx.ConnectionID == f.connectionID {
			subscriptionsToCleanup = append(subscriptionsToCleanup, subCtx)
		}
	}

	api.LogDebugf("[graphql-federation-tcp] 清理连接的所有订阅, ConnectionID: %s, 订阅数: %d",
		f.connectionID, len(subscriptionsToCleanup))

	// 取消所有订阅并清理
	for _, subCtx := range subscriptionsToCleanup {
		if subCtx.CancelFunc != nil {
			subCtx.CancelFunc()
		}
		delete(f.activeSubscriptions, subCtx.SubscriptionID)
		api.LogDebugf("[graphql-federation-tcp] 已取消订阅, SubscriptionID: %s", subCtx.SubscriptionID)
	}
}

// sendErrorResponse 发送错误响应
func (f *GraphqlFederationTCPFilter) sendErrorResponse(err error) api.FilterStatus {
	payload := map[string]interface{}{
		"data": nil,
		"errors": []map[string]interface{}{
			{
				"message":    err.Error(),
				"extensions": map[string]interface{}{"code": "INTERNAL_SERVER_ERROR"},
			},
		},
	}
	body, marshalErr := json.Marshal(payload)
	if marshalErr != nil {
		api.LogErrorf("[graphql-federation-tcp] 序列化错误响应失败: %v", marshalErr)
		return api.NetworkFilterStopIteration
	}

	// 如果是 WebSocket 连接，需要封装为 WebSocket 帧
	if f.isWebSocket {
		wsFrame := f.createWebSocketFrame(wsOpcodeText, body, true)
		encodedFrame := f.encodeWebSocketFrame(wsFrame)
		f.callbacks.Write(encodedFrame, false) // WebSocket 长连接，不是最后的数据
		return api.NetworkFilterStopIteration
	}

	// 通过 ConnectionCallback 写入响应数据
	f.callbacks.Write(body, true)         // true 表示这是最后的数据
	return api.NetworkFilterStopIteration // 停止迭代，因为我们已经处理了请求
}

// sendSuccessResponse 发送成功响应
func (f *GraphqlFederationTCPFilter) sendSuccessResponse(data []byte) api.FilterStatus {
	// 如果是 WebSocket 连接，需要封装为 WebSocket 帧
	if f.isWebSocket {
		wsFrame := f.createWebSocketFrame(wsOpcodeText, data, true)
		encodedFrame := f.encodeWebSocketFrame(wsFrame)
		f.callbacks.Write(encodedFrame, false) // WebSocket 长连接，不是最后的数据
		return api.NetworkFilterStopIteration
	}

	// 通过 ConnectionCallback 写入响应数据
	f.callbacks.Write(data, true)         // true 表示这是最后的数据
	return api.NetworkFilterStopIteration // 停止迭代，因为我们已经处理了请求
}

// isWebSocketFrame 检测数据是否为 WebSocket 帧格式
func (f *GraphqlFederationTCPFilter) isWebSocketFrame(data []byte) bool {
	if len(data) < wsMinFrameHeaderSize {
		return false
	}

	// 检查 WebSocket 帧的基本特征
	// 第一个字节：FIN (bit 7) + RSV (bits 4-6) + Opcode (bits 0-3)
	firstByte := data[0]
	opcode := firstByte & 0x0F

	// 检查操作码是否有效
	validOpcode := opcode == wsOpcodeContinuation ||
		opcode == wsOpcodeText ||
		opcode == wsOpcodeBinary ||
		opcode == wsOpcodeClose ||
		opcode == wsOpcodePing ||
		opcode == wsOpcodePong

	if !validOpcode {
		return false
	}

	// 第二个字节：MASK (bit 7) + Payload length (bits 0-6)
	// 客户端发送的帧必须被掩码（RFC 6455 Section 5.1）
	// 但为了兼容性，我们仍然尝试解析未掩码的帧（可能是服务器发送的）
	return true
}

// parseWebSocketFrame 解析 WebSocket 帧
func (f *GraphqlFederationTCPFilter) parseWebSocketFrame(data []byte) (*WebSocketFrame, int, error) {
	if len(data) < wsMinFrameHeaderSize {
		return nil, 0, errors.New("数据长度不足，无法解析 WebSocket 帧头")
	}

	frame := &WebSocketFrame{}

	// 解析第一个字节
	firstByte := data[0]
	frame.FIN = (firstByte & 0x80) != 0
	frame.RSV[0] = (firstByte & 0x40) != 0
	frame.RSV[1] = (firstByte & 0x20) != 0
	frame.RSV[2] = (firstByte & 0x10) != 0
	frame.Opcode = firstByte & 0x0F

	// 解析第二个字节
	secondByte := data[1]
	frame.Masked = (secondByte & 0x80) != 0
	payloadLen := uint64(secondByte & 0x7F)

	headerSize := 2
	payloadStart := 2

	// 解析扩展负载长度
	if payloadLen == 126 {
		if len(data) < 4 {
			return nil, 0, errors.New("数据长度不足，无法读取 16 位扩展长度")
		}
		frame.Length = uint64(binary.BigEndian.Uint16(data[2:4]))
		headerSize = 4
		payloadStart = 4
	} else if payloadLen == 127 {
		if len(data) < 10 {
			return nil, 0, errors.New("数据长度不足，无法读取 64 位扩展长度")
		}
		frame.Length = binary.BigEndian.Uint64(data[2:10])
		headerSize = 10
		payloadStart = 10
	} else {
		frame.Length = payloadLen
	}

	// 解析掩码密钥（如果存在）
	if frame.Masked {
		if len(data) < payloadStart+wsMaskingKeySize {
			return nil, 0, errors.New("数据长度不足，无法读取掩码密钥")
		}
		frame.MaskKey = make([]byte, wsMaskingKeySize)
		copy(frame.MaskKey, data[payloadStart:payloadStart+wsMaskingKeySize])
		headerSize += wsMaskingKeySize
		payloadStart += wsMaskingKeySize
	}

	// 检查是否有足够的负载数据
	totalFrameSize := headerSize + int(frame.Length)
	if len(data) < totalFrameSize {
		return nil, 0, fmt.Errorf("数据不完整，需要 %d 字节，当前只有 %d 字节", totalFrameSize, len(data))
	}

	// 提取负载数据
	frame.Payload = make([]byte, frame.Length)
	copy(frame.Payload, data[payloadStart:payloadStart+int(frame.Length)])

	// 如果帧被掩码，解码负载
	if frame.Masked {
		f.unmaskPayload(frame.Payload, frame.MaskKey)
	}

	return frame, totalFrameSize, nil
}

// unmaskPayload 解码掩码的负载数据 (RFC 6455 Section 5.3)
func (f *GraphqlFederationTCPFilter) unmaskPayload(payload []byte, maskKey []byte) {
	for i := 0; i < len(payload); i++ {
		payload[i] ^= maskKey[i%4]
	}
}

// processWebSocketFrames 处理 WebSocket 帧
func (f *GraphqlFederationTCPFilter) processWebSocketFrames() api.FilterStatus {
	processed := 0

	for {
		// 尝试解析一个完整的帧
		frame, frameSize, err := f.parseWebSocketFrame(f.buffer[processed:])
		if err != nil {
			errMsg := err.Error()
			// 如果是因为数据不完整，等待更多数据
			if strings.Contains(errMsg, "数据不完整") ||
				strings.Contains(errMsg, "数据长度不足") {
				// 保留未处理的数据在缓冲区
				if processed > 0 {
					f.buffer = f.buffer[processed:]
				}
				return api.NetworkFilterStopIteration
			}
			// 其他错误，记录并透传
			api.LogErrorf("[graphql-federation-tcp] 解析 WebSocket 帧失败: %v", err)
			return api.NetworkFilterContinue
		}

		processed += frameSize

		// 处理不同类型的帧
		switch frame.Opcode {
		case wsOpcodeText, wsOpcodeBinary:
			// 文本或二进制帧，处理负载数据
			if f.config != nil {
				status := f.processGraphQLRequest(frame.Payload)
				if status != api.NetworkFilterContinue {
					// 如果已经处理并发送了响应，移除已处理的数据
					f.buffer = f.buffer[processed:]
					return status
				}
			}

		case wsOpcodeClose:
			// 关闭帧
			api.LogDebugf("[graphql-federation-tcp] 收到 WebSocket 关闭帧")
			// 发送关闭帧响应
			closeFrame := f.createWebSocketFrame(wsOpcodeClose, nil, true)
			encodedFrame := f.encodeWebSocketFrame(closeFrame)
			f.callbacks.Write(encodedFrame, false)
			f.buffer = f.buffer[processed:]
			return api.NetworkFilterStopIteration

		case wsOpcodePing:
			// Ping 帧，回复 Pong
			api.LogDebugf("[graphql-federation-tcp] 收到 WebSocket Ping 帧")
			pongFrame := f.createWebSocketFrame(wsOpcodePong, frame.Payload, true)
			encodedFrame := f.encodeWebSocketFrame(pongFrame)
			f.callbacks.Write(encodedFrame, false)

		case wsOpcodePong:
			// Pong 帧，通常不需要特殊处理
			api.LogDebugf("[graphql-federation-tcp] 收到 WebSocket Pong 帧")

		case wsOpcodeContinuation:
			// 继续帧，需要与前面的帧合并（简化处理，这里直接透传）
			api.LogDebugf("[graphql-federation-tcp] 收到 WebSocket 继续帧")
		}

		// 如果缓冲区中没有更多数据，退出循环
		if processed >= len(f.buffer) {
			break
		}
	}

	// 移除已处理的数据
	if processed > 0 {
		f.buffer = f.buffer[processed:]
	}

	// 如果还有未处理的数据，继续等待
	if len(f.buffer) > 0 {
		return api.NetworkFilterStopIteration
	}

	return api.NetworkFilterContinue
}

// createWebSocketFrame 创建 WebSocket 帧
func (f *GraphqlFederationTCPFilter) createWebSocketFrame(opcode byte, payload []byte, fin bool) *WebSocketFrame {
	frame := &WebSocketFrame{
		FIN:     fin,
		Opcode:  opcode,
		Masked:  false, // 服务器发送的帧不需要掩码
		Length:  uint64(len(payload)),
		Payload: payload,
	}
	return frame
}

// encodeWebSocketFrame 编码 WebSocket 帧为字节数组
func (f *GraphqlFederationTCPFilter) encodeWebSocketFrame(frame *WebSocketFrame) []byte {
	// 计算帧头大小
	headerSize := 2 // 基本帧头
	if frame.Length > 125 {
		if frame.Length > 65535 {
			headerSize += 8 // 64 位扩展长度
		} else {
			headerSize += 2 // 16 位扩展长度
		}
	}

	// 服务器发送的帧不需要掩码，所以不需要添加掩码密钥

	// 创建帧缓冲区
	frameData := make([]byte, headerSize+int(frame.Length))

	// 编码第一个字节
	firstByte := byte(0)
	if frame.FIN {
		firstByte |= 0x80
	}
	if frame.RSV[0] {
		firstByte |= 0x40
	}
	if frame.RSV[1] {
		firstByte |= 0x20
	}
	if frame.RSV[2] {
		firstByte |= 0x10
	}
	firstByte |= frame.Opcode & 0x0F
	frameData[0] = firstByte

	// 编码第二个字节（服务器发送的帧不需要掩码）
	var secondByte byte
	if frame.Length <= 125 {
		secondByte = byte(frame.Length)
		frameData[1] = secondByte
		offset := 2
		copy(frameData[offset:], frame.Payload)
	} else if frame.Length <= 65535 {
		secondByte = 126
		frameData[1] = secondByte
		binary.BigEndian.PutUint16(frameData[2:4], uint16(frame.Length))
		copy(frameData[4:], frame.Payload)
	} else {
		secondByte = 127
		frameData[1] = secondByte
		binary.BigEndian.PutUint64(frameData[2:10], frame.Length)
		copy(frameData[10:], frame.Payload)
	}

	return frameData
}

// NewGraphqlFederationTCPFilter 创建新的 TCP Filter 实例
func NewGraphqlFederationTCPFilter(cfg *tcpFilterConfig, callbacks api.ConnectionCallback) api.DownstreamFilter {
	api.LogDebugf("[graphql-federation-tcp] 创建 GraphQL Federation TCP Filter")
	bufferSize := 4096
	if cfg != nil && cfg.BufferSize > 0 {
		bufferSize = cfg.BufferSize
	}
	return &GraphqlFederationTCPFilter{
		callbacks:           callbacks,
		config:              cfg,
		buffer:              make([]byte, 0, bufferSize),
		isWebSocket:         false,
		connectionID:        "",
		activeSubscriptions: make(map[string]*SubscriptionContext),
	}
}
