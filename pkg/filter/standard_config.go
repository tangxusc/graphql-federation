package filter

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/wundergraph/graphql-go-tools/execution/engine"
)

func ParseStandardGraphqlFederationConfig(config map[string]any) (*standardGraphqlFederationConfig, error) {
	conf := &standardGraphqlFederationConfig{
		SchemaRefreshInterval: time.Minute * 5,
		SchemaRefreshTimeout:  time.Minute * 1,
	}

	// 解析SubGraphqlConfig配置
	subGraphqlConfig, ok := config["sub_graphql_config"]
	if !ok {
		return nil, errors.New("missing sub_graphql_config")
	}

	// 将配置转换为JSON再解析到结构体中
	jsonData, err := json.Marshal(subGraphqlConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal sub_graphql_config: %v", err)
	}

	var subgraphConfigurations []*standardSubgraphConfiguration
	err = json.Unmarshal(jsonData, subgraphConfigurations)
	if err != nil {
		return nil, fmt.Errorf("failed to unmarshal sub_graphql_config: %v", err)
	}

	interfaceSubgraphConfigurations := make([]SubgraphConfiguration, len(subgraphConfigurations))
	for i, subgraphConfiguration := range subgraphConfigurations {
		interfaceSubgraphConfigurations[i] = subgraphConfiguration
	}
	conf.SetSubGraphqlConfig(interfaceSubgraphConfigurations)

	refreshInterval, ok := config["schema_refresh_interval"]
	if ok {
		refreshIntervalString, ok := refreshInterval.(string)
		if !ok {
			return nil, fmt.Errorf("schema_refresh_interval must be a string(like 1s, 1m, 1h)")
		}
		refreshIntervalDuration, err := time.ParseDuration(refreshIntervalString)
		if err != nil {
			return nil, fmt.Errorf("failed to parse schema_refresh_interval: %v", err)
		}
		conf.SchemaRefreshInterval = refreshIntervalDuration
	}
	refreshTimeout, ok := config["schema_refresh_timeout"]
	if ok {
		refreshTimeoutString, ok := refreshTimeout.(string)
		if !ok {
			return nil, fmt.Errorf("schema_refresh_timeout must be a string(like 1s, 1m, 1h)")
		}
		refreshTimeoutDuration, err := time.ParseDuration(refreshTimeoutString)
		if err != nil {
			return nil, fmt.Errorf("failed to parse schema_refresh_timeout: %v", err)
		}
		conf.SchemaRefreshTimeout = refreshTimeoutDuration
	}
	return conf, nil
}



type standardSubgraphConfiguration struct {
	ServiceName          string                      `json:"service_name"`
	GraphqlUrl           string                      `json:"graphql_url"`
	SubscriptionProtocol engine.SubscriptionProtocol `json:"subscription_protocol"`
	SubscriptionURL      string                      `json:"subscription_url"`
}

func (c *standardSubgraphConfiguration) GetServiceName() string {
	return c.ServiceName
}

func (c *standardSubgraphConfiguration) GetGraphqlUrl() string {
	return c.GraphqlUrl
}

func (c *standardSubgraphConfiguration) GetSubscriptionProtocol() engine.SubscriptionProtocol {
	return c.SubscriptionProtocol
}

func (c *standardSubgraphConfiguration) GetSubscriptionURL() string {
	return c.SubscriptionURL
}

type standardGraphqlFederationConfig struct {
	SubGraphqlConfig      []SubgraphConfiguration `json:"sub_graphql_config"`
	SchemaRefreshInterval time.Duration           `json:"schema_refresh_interval"`
	SchemaRefreshTimeout  time.Duration           `json:"schema_refresh_timeout"`
}

func (c *standardGraphqlFederationConfig) SetSubGraphqlConfig(subGraphqlConfig []SubgraphConfiguration) {
	c.SubGraphqlConfig = subGraphqlConfig
}

func (c *standardGraphqlFederationConfig) GetSubGraphqlConfig() []SubgraphConfiguration {
	return c.SubGraphqlConfig
}

func (c *standardGraphqlFederationConfig) GetSchemaRefreshInterval() time.Duration {
	return c.SchemaRefreshInterval
}

func (c *standardGraphqlFederationConfig) GetSchemaRefreshTimeout() time.Duration {
	return c.SchemaRefreshTimeout
}
