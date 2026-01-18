package filter

import (
	"context"
	"net/http"
	"time"

	"github.com/envoyproxy/envoy/contrib/golang/common/go/api"
	"github.com/jensneuse/abstractlogger"
	"github.com/wundergraph/graphql-go-tools/execution/engine"
	"github.com/wundergraph/graphql-go-tools/v2/pkg/engine/resolve"
)

type GraphqlFederationConfig interface {
	GetSubGraphqlConfig() []SubgraphConfiguration
	SetSubGraphqlConfig([]SubgraphConfiguration)
	GetSchemaRefreshInterval() time.Duration
	GetSchemaRefreshTimeout() time.Duration
}

type SubgraphConfiguration interface {
	GetServiceName() string
	GetGraphqlUrl() string
	GetSubscriptionProtocol() engine.SubscriptionProtocol
	GetSubscriptionURL() string
}

var configUpdateCh = make(chan GraphqlFederationConfig, 1)
var engineConfigFactory *engine.FederationEngineConfigFactory
var logger abstractlogger.Logger = &GraphqlFederationLoggerAdapter{}
var executionEngine *engine.ExecutionEngine

func start(ctx context.Context, current GraphqlFederationConfig) {
	ticker := time.NewTicker(current.GetSchemaRefreshInterval())
	var lastCfg GraphqlFederationConfig
	for {
		select {
		case <-ctx.Done():
			return
		case cfg := <-configUpdateCh:
			lastCfg = cfg
			updateGraphqlEngine(ctx, lastCfg)
			ticker.Reset(lastCfg.GetSchemaRefreshInterval())
		case <-ticker.C:
			updateGraphqlEngine(ctx, lastCfg)
		}
	}
}

func updateGraphqlEngine(ctx context.Context, cfg GraphqlFederationConfig) {
	api.LogDebugf("[graphql-federation] 更新graphql engine...")
	var subgraphsConfigs = make([]engine.SubgraphConfiguration, len(cfg.GetSubGraphqlConfig()), len(cfg.GetSubGraphqlConfig()))
	for i, configuration := range cfg.GetSubGraphqlConfig() {
		subgraphsConfigs[i] = engine.SubgraphConfiguration{
			Name:                 configuration.GetServiceName(),
			URL:                  configuration.GetGraphqlUrl(),
			SDL:                  "",
			SubscriptionUrl:      configuration.GetSubscriptionURL(),
			SubscriptionProtocol: configuration.GetSubscriptionProtocol(),
		}
	}
	client := http.DefaultClient
	client.Timeout = cfg.GetSchemaRefreshTimeout()
	engineConfigFactory = engine.NewFederationEngineConfigFactory(
		ctx,
		subgraphsConfigs,
		engine.WithFederationHttpClient(client),
	)
	engineConfig, err := engineConfigFactory.BuildEngineConfiguration()
	if err != nil {
		api.LogErrorf("[graphql-federation]build graphql federation engine configuration error:%v", err)
		return
	}

	executionEngine, err = engine.NewExecutionEngine(ctx, logger, engineConfig, resolve.ResolverOptions{
		MaxConcurrency: 1024,
	})
	if err != nil {
		api.LogErrorf("[graphql-federation]new graphql federation execution engine error:%v", err)
		return
	}
}
