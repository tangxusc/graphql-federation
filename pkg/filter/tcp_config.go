package filter

import (
	"github.com/envoyproxy/envoy/contrib/golang/common/go/api"
	"github.com/envoyproxy/envoy/contrib/golang/filters/network/source/go/pkg/network"
)

// GraphqlFederationTCPFilterFactory TCP Filter 工厂
type GraphqlFederationTCPFilterFactory struct {
	config *tcpFilterConfig
}

// CreateFilter 创建 Filter 实例
func (f *GraphqlFederationTCPFilterFactory) CreateFilter(cb api.ConnectionCallback) api.DownstreamFilter {
	api.LogDebugf("[graphql-federation-tcp] 创建 TCP Filter 实例")
	return NewGraphqlFederationTCPFilter(f.config, cb)
}

// GraphqlFederationTCPConfigFactory TCP Filter 配置工厂
type GraphqlFederationTCPConfigFactory struct{}

// CreateFactoryFromConfig 从配置创建 Filter 工厂
func (f *GraphqlFederationTCPConfigFactory) CreateFactoryFromConfig(config interface{}) network.FilterFactory {
	api.LogDebugf("[graphql-federation-tcp] 从配置创建 Filter 工厂")
	conf, ok := config.(*tcpFilterConfig)
	if !ok {
		api.LogErrorf("[graphql-federation-tcp] 配置类型错误")
		panic("unexpected tcpFilterConfig type")
	}

	return &GraphqlFederationTCPFilterFactory{
		config: conf,
	}
}
