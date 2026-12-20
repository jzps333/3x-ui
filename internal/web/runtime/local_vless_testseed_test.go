package runtime

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/xtls/xray-core/proxy/vless"
	"google.golang.org/protobuf/proto"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

// API-added users skip Xray-core's config loader, which gives VLESS users with fewer
// than four testseed values the inbound's settings.testseed (#7692).
func TestLocalVLESSUsersInheritInboundTestseed(t *testing.T) {
	const id = "11111111-1111-1111-1111-111111111111"
	inbound := &model.Inbound{
		Tag: "vless", Protocol: model.VLESS,
		Settings: `{"clients":[],"decryption":"none","testseed":[900,500,900,256]}`,
	}
	client := model.Client{Email: "user", ID: id, Flow: "xtls-rprx-vision", Enable: true}
	userMap := func(testseed any) map[string]any {
		return map[string]any{"email": "user", "id": id, "flow": "xtls-rprx-vision", "testseed": testseed}
	}
	inherited := []uint32{900, 500, 900, 256}
	tests := []struct {
		name string
		add  func(l *Local) error
		want []uint32
	}{
		{name: "AddClient", want: inherited, add: func(l *Local) error {
			_, err := l.AddClient(context.Background(), inbound, client)
			return err
		}},
		{name: "UpdateUser", want: inherited, add: func(l *Local) error {
			_, err := l.UpdateUser(context.Background(), inbound, "", client)
			return err
		}},
		{name: "AddUser with a short testseed", want: inherited, add: func(l *Local) error {
			return l.AddUser(context.Background(), inbound, userMap([]any{1.0, 2.0}))
		}},
		{name: "AddUsers", want: inherited, add: func(l *Local) error {
			return errors.Join(l.AddUsers(context.Background(), inbound, []UserAddOp{{User: userMap(nil)}})...)
		}},
		{name: "own testseed kept", want: []uint32{100, 200, 300, 400}, add: func(l *Local) error {
			return l.AddUser(context.Background(), inbound, userMap([]any{100.0, 200.0, 300.0, 400.0}))
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			local, core := newWireguardDeviceRuntime(t)
			if err := tt.add(local); err != nil {
				t.Fatal(err)
			}
			if len(core.users) != 1 {
				t.Fatalf("core got %d users, want 1", len(core.users))
			}
			account := new(vless.Account)
			if err := proto.Unmarshal((<-core.users).Account.Value, account); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(account.Testseed, tt.want) {
				t.Fatalf("core got testseed %v, want %v", account.Testseed, tt.want)
			}
		})
	}
}
