package main

import (
	"context"
	"flag"
	"log"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/tresteknoloji/terraform-provider-tres/internal/provider"
)

// Provider sürümü — release'de -ldflags ile set edilir (goreleaser).
var version = "dev"

func main() {
	var debug bool
	flag.BoolVar(&debug, "debug", false, "hata ayıklayıcı desteğiyle çalıştır")
	flag.Parse()

	err := providerserver.Serve(context.Background(), provider.New(version), providerserver.ServeOpts{
		Address: "registry.terraform.io/tresteknoloji/tres",
		Debug:   debug,
	})
	if err != nil {
		log.Fatal(err)
	}
}
