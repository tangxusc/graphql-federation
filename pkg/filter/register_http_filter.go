package filter

import (
	"context"

	xds "github.com/cncf/xds/go/xds/type/v3"
	"github.com/envoyproxy/envoy/contrib/golang/common/go/api"
	"github.com/envoyproxy/envoy/contrib/golang/filters/http/source/go/pkg/http"
	"google.golang.org/protobuf/types/known/anypb"
)

type GraphqlFederationPluginConfigParser struct {
}

func (p *GraphqlFederationPluginConfigParser) Parse(any *anypb.Any, callbacks api.ConfigCallbackHandler) (interface{}, error) {
	var err error
	configStruct := &xds.TypedStruct{}
	if err = any.UnmarshalTo(configStruct); err != nil {
		return nil, err
	}

	valuesMap := configStruct.Value.AsMap()
	var conf GraphqlFederationConfig
	conf, err = ParseStandardGraphqlFederationConfig(valuesMap)
	if err != nil {
		return nil, err
	}

	api.LogDebugf("[standard-graphql-federation] 解析配置完成...")
	go start(context.TODO(), conf)
	configUpdateCh <- conf
	return conf, nil
}

func (p *GraphqlFederationPluginConfigParser) Merge(parent interface{}, child interface{}) interface{} {
	parentConfig := parent.(GraphqlFederationConfig)
	childConfig := child.(GraphqlFederationConfig)

	newConfig := parentConfig
	if childConfig.GetSubGraphqlConfig() != nil {
		newConfig.SetSubGraphqlConfig(childConfig.GetSubGraphqlConfig())
	}
	api.LogDebugf("[standard-graphql-federation] 合并 新的 配置完成...")
	configUpdateCh <- newConfig
	return newConfig
}

const HttpFilterName = "graphql-federation-http"

func init() {
	http.RegisterHttpFilterFactoryAndConfigParser(
		HttpFilterName,
		func(c interface{}, callbacks api.FilterCallbackHandler) api.StreamFilter {
			api.LogDebugf("[graphql-federation] 创建graphql federation plugin factory...")
			conf, ok := c.(GraphqlFederationConfig)
			if !ok {
				api.LogErrorf("[graphql-federation] 配置错误...")
				panic("unexpected GraphqlFederationConfig type")
			}

			filter := NewGraphqlFederationFilter(conf, callbacks)
			api.LogDebugf("[graphql-federation] 配置filter完成...")
			return filter
		},
		&GraphqlFederationPluginConfigParser{})
}
