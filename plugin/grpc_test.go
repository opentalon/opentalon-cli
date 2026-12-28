package plugin

import (
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pluginpkg "github.com/opentalon/opentalon/pkg/plugin"
	"github.com/opentalon/opentalon/proto/pluginpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/types/known/emptypb"
)

// TestGRPCRoundTrip drives the plugin the way the host does: Init with the
// config, Capabilities, a Check, then an ExecuteBidi call.
func TestGRPCRoundTrip(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "p.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = pluginpkg.ServeListener(ln, NewHandler()) }()

	conn, err := grpc.NewClient("unix://"+sock, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	client := pluginpb.NewPluginServiceClient(conn)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	cfg, _ := json.Marshal(map[string]any{"workdir": t.TempDir(), "shell": "/bin/sh"})
	if _, err := client.Init(ctx, &pluginpb.PluginInitRequest{ConfigJson: string(cfg)}); err != nil {
		t.Fatal(err)
	}
	caps, err := client.Capabilities(ctx, &emptypb.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	if !caps.GetSupportsCallbacks() || len(caps.GetActions()) != 7 {
		t.Fatalf("caps: callbacks=%v actions=%d", caps.GetSupportsCallbacks(), len(caps.GetActions()))
	}

	chk, err := client.Check(ctx, &pluginpb.ToolCallRequest{Action: "bash", Args: map[string]string{"command": "sudo ls"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(chk.String(), "deny pattern") {
		t.Fatalf("check: %v", chk)
	}

	stream, err := client.ExecuteBidi(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(&pluginpb.HostMessage{Payload: &pluginpb.HostMessage_Call{Call: &pluginpb.ToolCallRequest{
		Id: "c1", Plugin: "cli", Action: "bash", Args: map[string]string{"command": "echo from-bidi"},
	}}}); err != nil {
		t.Fatal(err)
	}
	msg, err := stream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	res := msg.GetResult()
	if res == nil || res.GetCallId() != "c1" || !strings.Contains(res.GetContent(), "from-bidi") {
		t.Fatalf("result: %v", msg)
	}
}
