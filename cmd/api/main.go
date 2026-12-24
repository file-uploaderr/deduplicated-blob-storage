package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/signal"
	"syscall"

	"buf.build/go/protovalidate"
	"github.com/Auction-Application/be-auction-item/internal/blobstore"
	"github.com/Auction-Application/be-auction-item/internal/database"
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
	// todo manage secretCache when secret expires in the middle of running application
	secretCache, err := secretcache.New()
	maybeDie(err, "Cannot obtain secret for db connection:%v\n", err)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	dbConnPool, err := database.CreateConn(ctx, extractConnSettings(), secretCache)

	maybeDie(err, "Cannot create DB connection pool:%v\n", err)
	registerRPCFns, err := createRPC(ctx, dbConnPool)
	maybeDie(err, "Cannot create RPCs:%v\n", err)
	err = Run(9002, registerRPCFns)
	maybeDie(err, "Cannot create gRPC connection:%v\n", err)
}

func extractConnSettings() database.ConnSetting {
	return database.ConnSetting{
		SecretName: os.Getenv("SECRET_NAME"),
		HostName:   os.Getenv("DB_HOST_NAME"),
		Port:       os.Getenv("DB_PORT"),
		DBName:     os.Getenv("DB_NAME"),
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

func Run(port int, registerServers []func(*grpc.Server)) error {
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
