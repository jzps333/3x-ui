package service

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/xtls/xray-core/infra/conf"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/util/wirecodec"
)

// TestVlessTestseedValidatedOnSave pins #7693: a seed, top level or per user, that can make
// XtlsPadding draw from a zero bound or produce a negative padding length is rejected.
func TestVlessTestseedValidatedOnSave(t *testing.T) {
	const storedSettings = `{"clients":[],"decryption":"none"}`
	for _, operation := range []string{"add", "update"} {
		for _, tc := range []struct {
			name, testseed string
			rejected       bool
		}{
			{"zero bound at index 1", `[900,0,900,256]`, true},
			{"zero bound at index 3", `[900,500,900,0]`, true},
			{"negative value", `[900,-1,900,256]`, true},
			{"long padding below the content it pads", `[900,500,100,256]`, true},
			{"zero long padding with long padding on", `[900,500,0,256]`, true},
			{"long padding wraps int32", `[900,4294967295,900,256]`, true},
			{"short bound wraps int32", `[900,500,900,4294967295]`, true},
			{"long padding off", `[0,500,0,256]`, false},
			{"default seed written as floats", `[900.0,500,9e2,256]`, false},
			{"large short bound", `[900,500,900,100000]`, false},
			{"short seed the core replaces with its default", `[900,0]`, false},
			{"zero bound in a users entry", `[900,500,900,256],"users":[{"id":"` + testseedUserID + `","testseed":[900,0,900,256]}]`, true},
		} {
			t.Run(operation+"/"+tc.name, func(t *testing.T) {
				setupConflictDB(t)
				useTestRuntimeManager(t).SetLocalRuntimeOverride(&fakeNodeRuntime{})
				inbound := &model.Inbound{UserId: 1, Port: 32102, Protocol: model.VLESS, Settings: storedSettings, StreamSettings: `{"network":"tcp","security":"none"}`}
				if operation == "update" {
					if err := database.GetDB().Create(inbound).Error; err != nil {
						t.Fatal(err)
					}
				}
				inbound.Settings = `{"decryption":"none","testseed":` + tc.testseed + `}`
				svc := &InboundService{}
				var err error
				if operation == "add" {
					_, _, err = svc.AddInbound(inbound)
				} else {
					_, _, err = svc.UpdateInbound(inbound)
				}
				var rows []model.Inbound
				if dbErr := database.GetDB().Find(&rows).Error; dbErr != nil {
					t.Fatal(dbErr)
				}
				if !tc.rejected {
					if err != nil {
						t.Fatalf("valid testseed %s rejected: %v", tc.testseed, err)
					}
					if len(rows) != 1 || !reflect.DeepEqual(storedTestseed(t, rows[0].Settings), storedTestseed(t, `{"testseed":`+tc.testseed+`}`)) {
						t.Fatalf("testseed %s not saved as sent: %+v", tc.testseed, rows)
					}
					return
				}
				if wirecodec.InboundConfigReason(err) != wirecodec.InboundValidationFailed || !strings.Contains(err.Error(), "testseed") {
					t.Fatalf("error = %v, want an InboundValidationFailed testseed rejection", err)
				}
				if operation == "add" && len(rows) != 0 || operation == "update" && (len(rows) != 1 || rows[0].Settings != storedSettings) {
					t.Fatalf("rejected testseed %s changed the database: %+v", tc.testseed, rows)
				}
			})
		}
	}
}

const testseedUserID = "5f2eb9d6-3a2f-4a55-9812-6ea1e2f7a333"

func storedTestseed(t *testing.T, settings string) []float64 {
	t.Helper()
	var decoded struct {
		Testseed []float64 `json:"testseed"`
	}
	if err := json.Unmarshal([]byte(settings), &decoded); err != nil {
		t.Fatal(err)
	}
	return decoded.Testseed
}

// TestGetXrayConfig_HealsVlessTestseed covers rows saved before the #7693 check: Xray-core's own
// decode must accept the emitted settings, with unsafe seeds dropped and 900.0 written as 900.
func TestGetXrayConfig_HealsVlessTestseed(t *testing.T) {
	setupConflictDB(t)
	stream := `{"network":"tcp","security":"none"}`
	users := `"users":[{"id":"` + testseedUserID + `","flow":"xtls-rprx-vision","testseed":[900,0,900,256]}]`
	seedInboundConflict(t, "in-32103-tcp", "0.0.0.0", 32103, model.VLESS, stream, `{"clients":[],"decryption":"none","testseed":[900,500,100,256]}`)
	seedInboundConflict(t, "in-32104-tcp", "0.0.0.0", 32104, model.VLESS, stream, `{"decryption":"none","testseed":[900.0,500,9e2,256]}`)
	seedInboundConflict(t, "in-32105-tcp", "0.0.0.0", 32105, model.VLESS, stream, `{"decryption":"none",`+users+`}`)
	cfg, err := (&XrayService{}).GetXrayConfig()
	if err != nil {
		t.Fatalf("GetXrayConfig: %v", err)
	}
	want := map[string][][]uint32{"in-32103-tcp": {nil}, "in-32104-tcp": {{900, 500, 900, 256}}, "in-32105-tcp": {nil, nil}}
	for _, ic := range cfg.InboundConfigs {
		if seeds, ok := want[ic.Tag]; ok {
			if got := coreVlessTestseeds(t, ic.Settings); !reflect.DeepEqual(got, seeds) {
				t.Errorf("%s: core reads testseeds %v, want %v", ic.Tag, got, seeds)
			}
			delete(want, ic.Tag)
		}
	}
	if len(want) != 0 {
		t.Fatalf("inbounds missing from generated config: %v", want)
	}
}

type capturingRuntime struct {
	fakeNodeRuntime
	added []*model.Inbound
}

func (c *capturingRuntime) AddInbound(_ context.Context, ib *model.Inbound) error {
	c.added = append(c.added, ib)
	return nil
}

// TestSetInboundEnable_HealsVlessTestseed: the enable switch hot-adds the stored row without
// GetXrayConfig, so GenXrayInboundConfig itself must drop the unsafe seeds (#7693).
func TestSetInboundEnable_HealsVlessTestseed(t *testing.T) {
	setupConflictDB(t)
	rt := &capturingRuntime{}
	useTestRuntimeManager(t).SetLocalRuntimeOverride(rt)
	settings := `{"decryption":"none","testseed":[900,500,100,256],"users":[{"id":"` + testseedUserID + `","testseed":[900,0,900,256]}]}`
	seedInboundConflict(t, "in-32106-tcp", "0.0.0.0", 32106, model.VLESS, `{"network":"tcp","security":"none"}`, settings)
	var row model.Inbound
	if err := database.GetDB().Where("tag = ?", "in-32106-tcp").First(&row).Error; err != nil {
		t.Fatal(err)
	}
	if err := database.GetDB().Model(&row).Update("enable", false).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := (&InboundService{}).SetInboundEnable(row.Id, true); err != nil {
		t.Fatalf("SetInboundEnable: %v", err)
	}
	if len(rt.added) != 1 {
		t.Fatalf("hot-added %d inbounds, want 1", len(rt.added))
	}
	if got := coreVlessTestseeds(t, rt.added[0].GenXrayInboundConfig().Settings); !reflect.DeepEqual(got, [][]uint32{nil, nil}) {
		t.Fatalf("core reads testseeds %v from the hot-added inbound, want none", got)
	}
}

// coreVlessTestseeds builds settings with Xray-core's VLESS config and returns the inbound
// testseed followed by each user's own testseed.
func coreVlessTestseeds(t *testing.T, settings []byte) [][]uint32 {
	t.Helper()
	var c conf.VLessInboundConfig
	if err := json.Unmarshal(settings, &c); err != nil {
		t.Fatalf("Xray-core cannot decode %s: %v", settings, err)
	}
	if _, err := c.Build(); err != nil {
		t.Fatalf("Xray-core cannot build %s: %v", settings, err)
	}
	seeds := [][]uint32{c.Testseed}
	for _, raw := range c.Users {
		var user struct{ Testseed []uint32 }
		if err := json.Unmarshal(raw, &user); err != nil {
			t.Fatal(err)
		}
		seeds = append(seeds, user.Testseed)
	}
	return seeds
}
