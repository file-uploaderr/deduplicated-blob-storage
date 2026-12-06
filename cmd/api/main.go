package main

import (
	"fmt"
	"net"

	"buf.build/go/protovalidate"
	"github.com/Auction-Application/be-auction-item/internal/blobstore"
	"github.com/Auction-Application/be-auction-item/internal/database"
	"github.com/Auction-Application/be-auction-item/internal/server"
	"github.com/Auction-Application/be-auction-item/internal/valid"
	uploadFile "github.com/Auction-Application/be-auction-item/rpc/gen/upload_file/v1"
	uploadRoom "github.com/Auction-Application/be-auction-item/rpc/gen/upload_room/v1"
	"github.com/joho/godotenv"
	"google.golang.org/grpc"
)

// todo add logger
func main() {
	if err := godotenv.Load(); err != nil {
		fmt.Println("No .env found, when using environment variables")
		fmt.Println(err)
		return
	}

	fmt.Println("grpc server about to be run")
	err := Run(9002, createRpc())
	if err != nil {
		fmt.Println("Cannot run the grpc server")
		fmt.Println(err)
		return
	}
}

type Rpc struct {
	uploadRoom *server.UploadRoom
	blobStore  *blobstore.BlobStore
}

func createRpc() Rpc {
	databaseConnection := database.ConnectToDB()
	rpc := Rpc{
		uploadRoom: server.NewUploadRoom(databaseConnection),
		blobStore:  blobstore.NewBlobStore(databaseConnection),
	}
	return rpc
}

func Run(port int, rpc Rpc) error {
	listener, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		fmt.Println("failed to start the server")
		return err
	}

	defer listener.Close()

	protoValidate, err := protovalidate.New()
	if err != nil {
		fmt.Println("failed to create protovalidate validators")
	}

	opts := []grpc.ServerOption{
		grpc.ChainUnaryInterceptor(valid.Validate(protoValidate), valid.ErrorResponseInterceptor()),
	}

	grpcServer := grpc.NewServer(opts...)
	// todo register by passing values, not here
	uploadRoom.RegisterUploadRoomServiceServer(grpcServer, rpc.uploadRoom)
	uploadFile.RegisterFileUploadServiceServer(grpcServer, rpc.blobStore)

	fmt.Println("Listening...")

	if err := grpcServer.Serve(listener); err != nil {
		fmt.Println("error in listening the server")
		return err
	}

	return nil
}
