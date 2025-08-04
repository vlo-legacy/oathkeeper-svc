package redisclient

import (
	"context"
	"fmt"
	"time"

	"github.com/go-redis/redis/v8"
	"github.com/ory/oathkeeper/driver/configuration"
)

type RedisClientProvider interface {
	GetRedisClient() *RedisClient
}

type RedisClientDependencies interface {
	configuration.ConfigProvider
}

type RedisClient struct {
	d      RedisClientDependencies
	client *redis.Client
}

func NewRedisClient(d RedisClientDependencies) *RedisClient {
	configProvider := d.ConfigProvider()
	redisConfig, err := configProvider.RedisConfig()
	if err != nil {
		panic("Failed to get Redis configuration: " + err.Error())
	} else {
		fmt.Println("Using Redis configuration:", redisConfig)
	}
	client := redis.NewClient(&redis.Options{
		Addr:     redisConfig.Address,
		Password: redisConfig.Password,
		DB:       redisConfig.DB,
	})

	statusCmd := client.Ping(context.Background()) // Test connection to Redis
	if statusCmd.Err() != nil {
		panic("Failed to connect to Redis: " + statusCmd.Err().Error())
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
