package cache_test

import (
	"context"
	"fmt"
	"time"

	"github.com/datakaveri/dx-common-go/platform/cache"
)

// GetOrLoad returns the cached value, or calls the loader once and caches what
// it returns for the scope's TTL. Here the in-process store stands in for
// Redis; a service gets its cache from bootstrap (app.Cache()) instead.
func ExampleGetOrLoad() {
	ctx := context.Background()
	tiles := cache.New(cache.NewMemory()).Namespace("tile").TTL(time.Minute)

	renders := 0
	render := func(context.Context) ([]byte, error) {
		renders++
		return []byte{0x1a, 0x02}, nil
	}

	for range 3 {
		tile, err := cache.GetOrLoad(ctx, tiles, "roads/WebMercatorQuad/3/2/1", render)
		if err != nil {
			fmt.Println(err)
			return
		}
		fmt.Printf("% x\n", tile)
	}
	fmt.Println("rendered", renders, "time(s)")
	// Output:
	// 1a 02
	// 1a 02
	// 1a 02
	// rendered 1 time(s)
}

// A key is the prefix, the namespaces and the caller's key, joined with ':'.
// Without a prefix or a namespace the key is exactly the caller's, which is
// how a service keeps the key names it already has in Redis.
func ExampleScope_Key() {
	plain := cache.New(cache.NewMemory())
	fmt.Println(plain.Key("ogc:tile:roads:3:2:1"))

	// bootstrap prefixes every key with the service name.
	service := cache.New(cache.NewMemory(), cache.WithPrefix("dx-dataplane-ogc-go"))
	fmt.Println(service.Namespace("tile").Key("roads:3:2:1"))
	// Output:
	// ogc:tile:roads:3:2:1
	// dx-dataplane-ogc-go:tile:roads:3:2:1
}
