package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"buf.build/go/protovalidate"
	"github.com/Auction-Application/be-auction-item/internal/blobstore"
	"github.com/Auction-Application/be-auction-item/internal/database/dbconn"
	"github.com/Auction-Application/be-auction-item/internal/server"
	"github.com/Auction-Application/be-auction-item/internal/valid"
	uploadFile "github.com/Auction-Application/be-auction-item/rpc/gen/upload_file/v1"
	uploadRoom "github.com/Auction-Application/be-auction-item/rpc/gen/upload_room/v1"
	"github.com/aws/aws-secretsmanager-caching-go/v2/secretcache"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"
	"google.golang.org/grpc"
)

func die(msg string, args ...any) {
	fmt.Fprintf(os.Stderr, msg+"\n", args...)
	os.Exit(1)
}

func maybeDie(err error, msg string, args ...any) {
	if err != nil {
		die(msg, args...)
	}
}

// todo add logger
func main() {
	err := godotenv.Load()
	maybeDie(err, "No .env found, when using environment variables:%v\n", err)
	// todo manage secretCache when secret expires in the middle of application process
	secretCache, err := secretcache.New(func(c *secretcache.Cache) {
		c.CacheConfig.MaxCacheSize = 1024
		c.CacheConfig.CacheItemTTL = time.Hour.Nanoseconds()
	})
	maybeDie(err, "Cannot initialize secret cache:%v\n", err)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	dbConnPool, err := dbconn.CreateConn(ctx, createPoolSetting(), secretCache)

	maybeDie(err, "Cannot create DB connection pool:%v\n", err)
	defer dbConnPool.Close()
	registerRPCFns, err := createRPC(ctx, dbConnPool)
	maybeDie(err, "Cannot create RPCs:%v\n", err)
	err = run(9002, registerRPCFns)
	maybeDie(err, "Cannot create gRPC connection:%v\n", err)
}

func createPoolSetting() dbconn.DBPoolSetting {
	return dbconn.DBPoolSetting{
		ConnSetting: extractConnSettings(),
		ConnPoolSetting: dbconn.ConnPoolSetting{
			MaxConns:              16,
			MaxConnIdleTime:       30 * time.Minute,
			MaxConnLifetime:       time.Hour,
			MaxConnLifetimeJitter: 5 * time.Minute,
			MinConns:              2,
			MinIdleConns:          2,
			HealthCheckPeriod:     time.Minute,
			ConnectTimeout:        time.Second * 5,
			PingTimeout:           5 * time.Second,
		},
	}
}

func extractConnSettings() dbconn.ConnSetting {
	return dbconn.ConnSetting{
		SecretName: new(os.Getenv("SECRET_NAME")),
		HostName:   new(os.Getenv("DB_HOST_NAME")),
		Port:       new(os.Getenv("DB_PORT")),
		DBName:     new(os.Getenv("DB_NAME")),
	}
}

func createRPC(ctx context.Context, connectionPool *pgxpool.Pool) ([]func(*grpc.Server), error) {
	blobStoreImplementation, err := blobstore.NewBlobStore(ctx, connectionPool, os.Getenv("BUCKET_NAME"))
	if err != nil {
		return nil, err
	}
	uploadRoomImplementation := server.NewUploadRoom(connectionPool)
	rpcs := []func(*grpc.Server){func(g *grpc.Server) {
		uploadRoom.RegisterUploadRoomServiceServer(g, uploadRoomImplementation)
	}, func(g *grpc.Server) {
		uploadFile.RegisterFileUploadServiceServer(g, blobStoreImplementation)
	}}
	return rpcs, nil
}

func run(port int, registerServers []func(*grpc.Server)) error {
	listener, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		// todo add structured logging
		fmt.Println("failed to start the server")
		return err
	}

	defer listener.Close()

	protoValidate, err := protovalidate.New()
	if err != nil {
		// todo add structured logging
		fmt.Println("failed to create protovalidate validators")
		return err
	}

	opts := []grpc.ServerOption{
		grpc.ChainUnaryInterceptor(valid.Validate(protoValidate), valid.ErrorResponseInterceptor()),
	}

	grpcServer := grpc.NewServer(opts...)
	for _, fn := range registerServers {
		fn(grpcServer)
	}

	// todo add structured logging
	fmt.Println("Listening...")

	if err := grpcServer.Serve(listener); err != nil {
		// todo add structured logging
		fmt.Println("error in listening the server")
		return err
	}

	return nil
}
