package iprisk

import (
	"github.com/Wei-Shaw/sub2api/internal/pkg/geoip"
	"github.com/redis/go-redis/v9"
)

type CountryResolver = geoip.CountryResolver
type GeoJSResolver = geoip.GeoJSResolver

func NewGeoJSResolver(cache *redis.Client) *GeoJSResolver {
	return geoip.NewGeoJSResolver(cache, redisPrefix)
}
