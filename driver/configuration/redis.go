package configuration

type RedisConfig struct {
	Address     string `koanf:"addr" json:"addr"`
	Password    string `koanf:"password" json:"password"`
	DB          int    `koanf:"db" json:"db"`
	ClusterMode bool   `koanf:"cluster_mode" json:"cluster_mode"`
}
