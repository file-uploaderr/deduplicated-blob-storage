package dbconn

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"time"

	"github.com/aws/aws-secretsmanager-caching-go/v2/secretcache"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type storedSecret struct {
	Username *string `json:"username"`
	Password *string `json:"password"`
}

type ConnSetting struct {
	SecretName *string
	HostName   *string
	Port       *string
	DBName     *string
}

type ConnPoolSetting struct {
	MaxConns              int32
	MaxConnIdleTime       time.Duration
	MaxConnLifetime       time.Duration
	MaxConnLifetimeJitter time.Duration
	MinConns              int32
	MinIdleConns          int32
	HealthCheckPeriod     time.Duration
	ConnectTimeout        time.Duration
	PingTimeout           time.Duration
}

type DBPoolSetting struct {
	ConnSetting
	ConnPoolSetting
}

type secretSetting struct {
	ConnSetting
	dbCredentialsCache *secretcache.Cache
}

func newSetting(setting ConnSetting, dbCredentialsCache *secretcache.Cache) (secretSetting, error) {
	return secretSetting{
		dbCredentialsCache: dbCredentialsCache,
		ConnSetting:        setting,
	}, nil
}

func (s *secretSetting) makeConnString() string {
	urlValue := &url.URL{
		Scheme:   "postgres",
		Host:     *s.HostName + ":" + *s.Port,
		Path:     *s.DBName,
		RawQuery: "sslmode=require",
	}

	return urlValue.String()
}

type connPoolBeforeConnectFn = func(ctx context.Context, cc *pgx.ConnConfig) error

func (s *secretSetting) retrieveSecretFn() connPoolBeforeConnectFn {
	return func(ctx context.Context, cc *pgx.ConnConfig) error {
		// todo manage secretCache when secret expires in the middle of application process
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		secretValue, err := s.dbCredentialsCache.GetSecretStringWithContext(ctx, *s.SecretName)
		if err != nil {
			return fmt.Errorf("cannot obtain secret:%w", err)
		}

		var storedSecretValue storedSecret

		err = json.Unmarshal([]byte(secretValue), &storedSecretValue)
		if err != nil {
			return fmt.Errorf("cannot unmarshal secret:%w", err)
		}
		cc.User = *storedSecretValue.Username
		cc.Password = *storedSecretValue.Password
		return nil
	}
}

type connectionConfig struct {
	connectionString string
	ConnPoolSetting
}

func CreateConn(ctx context.Context, settings DBPoolSetting, dbCredentialsCache *secretcache.Cache) (*pgxpool.Pool, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second*6)
	defer cancel()
	dbSetting, err := newSetting(settings.ConnSetting, dbCredentialsCache)
	if err != nil {
		return nil, err
	}
	connConfig := connectionConfig{
		connectionString: dbSetting.makeConnString(),
		ConnPoolSetting:  settings.ConnPoolSetting,
	}
	return newPool(ctx, connConfig, dbSetting.retrieveSecretFn())
}

func newPool(ctx context.Context, connConfig connectionConfig, beforeConnect connPoolBeforeConnectFn) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(connConfig.connectionString)
	if err != nil {
		return nil, fmt.Errorf("cannot parse db connection string: %w", err)
	}

	cfg.MaxConns = connConfig.MaxConns
	cfg.MaxConnIdleTime = connConfig.MaxConnIdleTime
	cfg.MaxConnLifetime = connConfig.MaxConnLifetime
	cfg.MaxConnLifetimeJitter = connConfig.MaxConnLifetimeJitter
	cfg.MinConns = connConfig.MinConns
	cfg.MinIdleConns = connConfig.MinIdleConns
	cfg.HealthCheckPeriod = connConfig.HealthCheckPeriod
	cfg.ConnConfig.ConnectTimeout = connConfig.ConnectTimeout
	cfg.PingTimeout = connConfig.PingTimeout

	cfg.BeforeConnect = beforeConnect

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("cannot create pool: %w", err)
	}

	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("cannot ping database: %w", err)
	}

	return pool, nil
}
