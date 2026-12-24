package database

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/aws/aws-secretsmanager-caching-go/v2/secretcache"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type storedSecret struct {
	Username string
	Password string
}

type ConnSetting struct {
	SecretName string
	HostName   string
	Port       string
	DBName     string
}

func getSecret(setting ConnSetting, dbCredentialsCache *secretcache.Cache) (storedSecret, error) {
	secretValue, err := dbCredentialsCache.GetSecretString(setting.SecretName)
	if err != nil {
		return storedSecret{}, err
	}

	var storedSecretValue storedSecret

	err = json.Unmarshal([]byte(secretValue), &storedSecretValue)
	if err != nil {
		return storedSecret{}, err
	}
	return storedSecretValue, nil
}

func makeConnString(setting ConnSetting, secretValue storedSecret) string {
	urlValue := &url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(secretValue.Username, secretValue.Password),
		Host:     setting.HostName + ":" + setting.Port,
		Path:     setting.DBName,
		RawQuery: "sslmode=require",
	}

	return urlValue.String()
}

func CreateConn(ctx context.Context, setting ConnSetting, dbCredentialsCache *secretcache.Cache) (*pgxpool.Pool, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second*6)
	defer cancel()
	dbSecret, err := getSecret(setting, dbCredentialsCache)
	if err != nil {
		return nil, err
	}
	connString := makeConnString(setting, dbSecret)
	return newPool(ctx, connString)
}

func newPool(ctx context.Context, connectionString string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(connectionString)
	if err != nil {
		return nil, fmt.Errorf("cannot parse db connection string: %w", err)
	}

	cfg.MaxConns = 16
	cfg.MaxConnIdleTime = 30 * time.Minute
	cfg.MaxConnLifetime = time.Hour
	cfg.MaxConnLifetimeJitter = 5 * time.Minute
	cfg.MinConns = 2
	cfg.MinIdleConns = 2
	cfg.HealthCheckPeriod = time.Minute
	cfg.ConnConfig.ConnectTimeout = time.Second * 5
	cfg.PingTimeout = 5 * time.Second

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

type (
	ForeignKeyName             string
	foreignKeyViolationMessage map[ForeignKeyName][]StorageField
)

type StorageField struct {
	Subject     string
	Description string
}

// todo make error msg take parameter
var databaseConstraint = foreignKeyViolationMessage{
	"blob_upload_attempts_upload_room_id_fkey": []StorageField{
		{
			Subject:     "Storage",
			Description: "upload room id does not match",
		},
	},
	// todo make uniq index verfied column, not upload_state column
	// todo implement ALREADY_EXISTS grpc code
	"idx_unq_blob_attmpts_sha256_upload_room_id_upload_state": []StorageField{
		{
			Subject:     "Storage",
			Description: "file with same sha256 hash and lotId whose upload has not been completed already exists",
		},
	},
}

func (fkConstraint foreignKeyViolationMessage) getErrorMessage(fkName ForeignKeyName) ([]StorageField, bool) {
	errMessage, ok := fkConstraint[fkName]
	if !ok {
		return nil, false
	}
	return errMessage, true
}

func isStorageError(err error) (*pgconn.PgError, bool) {
	pgError, ok := errors.AsType[*pgconn.PgError](err)
	if !ok {
		return nil, false
	}

	return pgError, true
}

func DeriveIfStorageErrorMessage(err error) ([]StorageField, bool) {
	pgError, ok := isStorageError(err)
	if !ok {
		return nil, false
	}

	return databaseConstraint.getErrorMessage(ForeignKeyName(pgError.ConstraintName))
}

func IsRowNotFound(err error) bool {
	return errors.Is(err, pgx.ErrNoRows)
}
