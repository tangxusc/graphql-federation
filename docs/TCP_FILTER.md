# Envoy Golang TCP Filter 扩展实现

本文档说明如何在 Envoy Golang filter 中实现对 TCP 的扩展。

## 概述

Envoy 支持两种类型的 Golang filter：
1. **HTTP Filter** - 工作在 HTTP 层，处理 HTTP 请求和响应
2. **Network Filter (TCP Filter)** - 工作在 TCP 层，处理原始 TCP 数据流

本项目现在同时支持两种类型的 filter。

## TCP Filter 实现

### 文件结构

TCP filter 的实现包含以下文件：

- `pkg/filter/tcp_filter.go` - TCP filter 的主要实现
- `pkg/filter/tcp_config.go` - TCP filter 的配置解析和工厂
- `pkg/filter/register_tcp_filter.go` - TCP filter 的注册

### 核心接口

TCP filter 需要实现 `api.DownstreamFilter` 接口：

```go
type DownstreamFilter interface {
    // 当新连接建立时调用
    OnNewConnection() FilterStatus
    // 当接收到下游数据时调用
    OnData(buffer []byte, endOfStream bool) FilterStatus
    // 当向上游写入数据时调用
    OnWrite(buffer []byte, endOfStream bool) FilterStatus
    // 处理连接事件
    OnEvent(event ConnectionEvent)
}
```

### FilterStatus 常量

- `api.NetworkFilterContinue` - 继续处理，传递给下一个 filter
- `api.NetworkFilterStopIteration` - 停止迭代，等待更多数据或处理完成

### 主要方法说明

#### OnNewConnection()

当新的 TCP 连接建立时调用，可以在这里初始化连接相关的状态。

#### OnData(buffer []byte, endOfStream bool)

当接收到下游（客户端）数据时调用：
- `buffer`: 接收到的数据（字节数组）
- `endOfStream`: 是否为数据流的最后一段

**注意事项：**
- 如果数据不完整（`endOfStream = false`），可以缓冲数据并返回 `NetworkFilterStopIteration`
- 当 `endOfStream = true` 时，应该处理完整的数据

#### OnWrite(buffer []byte, endOfStream bool)

当向上游写入数据时调用，可以在这里修改响应数据。

#### OnEvent(event ConnectionEvent)

处理连接事件，如连接关闭等。

### 配置结构

TCP filter 的配置结构：

```go
type tcpFilterConfig struct {
    EnableGraphQLProcessing bool                    // 是否启用 GraphQL 处理
    SubGraphqlConfig        []*SubgraphConfiguration // 子图配置
    SchemaRefreshInterval   time.Duration           // Schema 刷新间隔
    SchemaRefreshTimeout    time.Duration           // Schema 刷新超时
    BufferSize              int                     // 缓冲区大小
}
```

## Envoy 配置示例

在 Envoy 配置文件中使用 TCP filter：

```yaml
listeners:
  - name: listener_tcp
    address:
      socket_address:
        protocol: TCP
        address: 0.0.0.0
        port_value: 10001
    filter_chains:
      - filters:
        - name: envoy.filters.network.golang
          typed_config:
            "@type": type.googleapis.com/envoy.extensions.filters.network.golang.v3alpha.Config
            library_id: graphql-federation-tcp
            library_path: "/etc/envoy/graphql-federation_arm64.so"
            plugin_name: graphql-federation-tcp
            plugin_config:
              "@type": type.googleapis.com/xds.type.v3.TypedStruct
              value:
                enable_graphql_processing: true
                buffer_size: 4096
                schema_refresh_interval: "5m"
                schema_refresh_timeout: "1m"
                sub_graphql_config:
                  - service_name: 'service1'
                    graphql_url: 'http://service1:4001/graphql'
                    subscription_url: 'ws://service1:4001/graphql'
```

## 与 HTTP Filter 的区别

| 特性 | HTTP Filter | TCP Filter |
|------|------------|------------|
| 工作层级 | HTTP 层 | TCP 层 |
| 数据格式 | HTTP 请求/响应 | 原始字节流 |
| 接口 | `api.StreamFilter` | `api.DownstreamFilter` |
| 回调方法 | `DecodeHeaders`, `DecodeData`, `EncodeHeaders`, `EncodeData` | `OnNewConnection`, `OnData`, `OnWrite`, `OnEvent` |
| 数据访问 | `api.BufferInstance` | `[]byte` |
| 状态码 | `api.StatusType` | `api.FilterStatus` |
| 注册方式 | `http.RegisterHttpFilterFactoryAndConfigParser` | `network.RegisterNetworkFilterConfigFactory` + `network.RegisterNetworkFilterConfigParser` |

## 使用场景

TCP filter 适用于以下场景：

1. **协议无关的处理** - 需要在 TCP 层进行数据处理，不依赖 HTTP 协议
2. **自定义协议** - 实现自定义的 TCP 协议处理
3. **性能优化** - 在 TCP 层进行早期处理，避免 HTTP 解析开销
4. **透明代理** - 需要处理非 HTTP 的 TCP 流量

## 注意事项

1. **数据缓冲** - TCP 数据可能分多次到达，需要适当缓冲
2. **连接管理** - 需要正确处理连接关闭事件
3. **错误处理** - 需要妥善处理解析错误和网络错误
4. **性能考虑** - TCP filter 处理的是原始字节流，需要注意性能影响

## 测试

可以使用 `nc` (netcat) 或 `telnet` 工具测试 TCP filter：

```bash
# 发送 JSON 格式的 GraphQL 请求
echo '{"query": "{ __typename }"}' | nc localhost 10001
```

## 参考资源

- [Envoy Network Filter 文档](https://www.envoyproxy.io/docs/envoy/latest/configuration/listeners/network_filters/golang_filter)
- [Envoy Golang Filter 示例](https://github.com/envoyproxy/envoy/tree/main/examples/golang-network-filter)
