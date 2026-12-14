// Pre-merge smoke test: exercise the client_credentials proxy client against a
// real proxy and its issuer. Run with:
//
//	PANDA_SMOKE_PROXY_URL=<proxy URL> PANDA_SMOKE_ISSUER_URL=<issuer URL> \
//	PANDA_SMOKE_USERNAME=<service account> PANDA_SMOKE_PASSWORD=<app password> go run ./scripts/ccsmoke
package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/panda/pkg/proxy"
)

func main() {
	log := logrus.New()
	log.SetLevel(logrus.DebugLevel)

	for _, name := range []string{"PANDA_SMOKE_PROXY_URL", "PANDA_SMOKE_ISSUER_URL"} {
		if os.Getenv(name) == "" {
			log.Fatalf("%s is not set", name)
		}
	}

	c := proxy.NewClient(log, proxy.ClientConfig{
		Name:              "smoke",
		URL:               os.Getenv("PANDA_SMOKE_PROXY_URL"),
		IssuerURL:         os.Getenv("PANDA_SMOKE_ISSUER_URL"),
		ClientID:          "panda-proxy",
		AuthMode:          proxy.AuthModeClientCredentials,
		Username:          os.Getenv("PANDA_SMOKE_USERNAME"),
		Password:          os.Getenv("PANDA_SMOKE_PASSWORD"),
		DiscoveryInterval: 0,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	if err := c.Start(ctx); err != nil {
		log.WithError(err).Fatal("start failed")
	}

	fmt.Println("discovered:", c.Ready())

	// Token mint + cache: two RegisterTokens should reuse the cached token.
	t1 := c.RegisterToken()
	c.RevokeToken()
	t2 := c.RegisterToken()
	c.RevokeToken()
	fmt.Println("token minted:", len(t1) > 0, "| cached reuse:", t1 == t2)
}
