package filter

import (
	xds "github.com/cncf/xds/go/xds/type/v3"
	"github.com/envoyproxy/envoy/contrib/golang/common/go/api"
	"github.com/envoyproxy/envoy/contrib/golang/filters/network/source/go/pkg/network"
	"google.golang.org/protobuf/types/known/anypb"
)

type tcpFilterConfig struct {
	GraphqlFederationConfig `json:",inline"`
	// BufferSize 缓冲区大小（字节）
	BufferSize int `json:"buffer_size"`
}

// GraphqlFederationTCPConfigParser TCP Filter 配置解析器
type GraphqlFederationTCPConfigParser struct {
}

// ParseConfig 解析 TCP Filter 配置（实现 network.ConfigParser 接口）
func (p *GraphqlFederationTCPConfigParser) ParseConfig(any *anypb.Any) interface{} {
	var err error
	configStruct := &xds.TypedStruct{}
	if err = any.UnmarshalTo(configStruct); err != nil {
		return nil
	}
	valuesMap := configStruct.Value.AsMap()
	config, err := ParseStandardGraphqlFederationConfig(valuesMap)
	if err != nil {
		return nil
	}
	tcpFilterConfig := &tcpFilterConfig{
		GraphqlFederationConfig: config,
		BufferSize:              4096,
	}

	bufferSize, ok := valuesMap["buffer_size"]
	if !ok {
		api.LogErrorf("[graphql-federation-tcp] 解析配置失败: %v", err)
		return nil
	}
	if size, ok := bufferSize.(float64); ok {
		tcpFilterConfig.BufferSize = int(size)
	} else if size, ok := bufferSize.(int); ok {
		tcpFilterConfig.BufferSize = size
	}
	return tcpFilterConfig
}

func init() {
	// 注册 TCP/Network Filter 配置工厂
	network.RegisterNetworkFilterConfigFactory(
		TCPFilterName,
		&GraphqlFederationTCPConfigFactory{},
	)
	// 注册 TCP/Network Filter 配置解析器
	network.RegisterNetworkFilterConfigParser(
		&GraphqlFederationTCPConfigParser{},
	)
}
