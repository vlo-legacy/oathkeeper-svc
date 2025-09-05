package redisclient

import (
	"context"
	"fmt"
	"time"

	"github.com/ory/oathkeeper/driver/configuration"
	"github.com/redis/go-redis/v9"
)

type RedisClientProvider interface {
	GetRedisClient() *RedisClient
}

type RedisClientDependencies interface {
	configuration.ConfigProvider
}

type RedisClient struct {
	d      RedisClientDependencies
	client *redis.ClusterClient
}

func NewRedisClient(d RedisClientDependencies) *RedisClient {
	configProvider := d.ConfigProvider()
	redisConfig, err := configProvider.RedisConfig()
	if err != nil {
		fmt.Println("Failed to get Redis configuration: " + err.Error())
	} else {
		fmt.Println("Using Redis configuration:", redisConfig)
	}
	client := redis.NewClusterClient(&redis.ClusterOptions{
		Addrs: []string{redisConfig.Address},
	})

	statusCmd := client.Ping(context.Background()) // Test connection to Redis
	if statusCmd.Err() != nil {
		fmt.Println("Failed to connect to Redis:", statusCmd.Err())
	} else {
		fmt.Println("Connected to Redis successfully")
	}

	return &RedisClient{
		d:      d,
		client: client,
	}
}

func (r *RedisClient) Get(ctx context.Context, key string) *redis.StringCmd {
	cmd := r.client.Get(ctx, key)
	if cmd.Err() != nil {
		return cmd
	}
	return cmd
}

func (r *RedisClient) Set(ctx context.Context, key string, value interface{}, expiration time.Duration) *redis.StatusCmd {
	return r.client.Set(ctx, key, value, expiration)
}
