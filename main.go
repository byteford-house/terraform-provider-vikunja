package main

import (
	"context"
	"flag"
	"log"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"

	"github.com/byteford-house/terraform-provider-vikunja/internal/provider"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	var debug bool
	flag.BoolVar(&debug, "debug", false, "run the provider with support for debuggers like delve")
	flag.Parse()

	err := providerserver.Serve(context.Background(), provider.New(version), providerserver.ServeOpts{
		// Placeholder address until the provider is published (out of scope for now).
		Address: "registry.terraform.io/byteford-house/vikunja",
		Debug:   debug,
	})
	if err != nil {
		log.Fatal(err.Error())
	}
}
