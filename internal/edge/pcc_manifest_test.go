package edge

import (
	"testing"
	"time"
)

// ems_mvp_edge_shadow_spec.md §5.4.1 (ems-spec 1014523): the regulator's
// figures come with the manifest, over the config, each tick — no
// restart; the optional ones left 0 keep the config's; out of bounds the
// manifest is refused.
func TestPCCRegulatorFromTheManifest(t *testing.T) {
	cfg := zeCfg(t)
	m := &Manifest{PCC: &ManifestPCC{TargetKw: 3, DeadbandKw: 5, SettleS: 2}}
	got := pccConfig(cfg.Control, m)
	if got.PCCTargetKw != 3 || got.PCCDeadbandKw != 5 || got.PCCSettle != 2*time.Second || got.PCCWindow != cfg.Control.PCCWindow || got.PCCGain != cfg.Control.PCCGain {
		t.Fatalf("figures in force: %+v", got)
	}
	if c := pccConfig(cfg.Control, &Manifest{}); c.PCCTargetKw != cfg.Control.PCCTargetKw {
		t.Fatalf("without them, the config's: %+v", c)
	}

	r := newPCCRegulator(cfg.Control)
	decide(tickAt(testTS, nil), m, cfg, r)
	if r.cfg.PCCTargetKw != 3 || r.cfg.PCCDeadbandKw != 5 {
		t.Fatalf("the live regulator: %+v", r.cfg)
	}
	decide(tickAt(testTS.Add(time.Second), nil), nil, cfg, r)
	if r.cfg.PCCTargetKw != cfg.Control.PCCTargetKw {
		t.Fatalf("no manifest: back to the config: %+v", r.cfg)
	}

	for _, p := range []ManifestPCC{{TargetKw: 51, DeadbandKw: 5}, {TargetKw: 3, DeadbandKw: 2}, {TargetKw: 3, DeadbandKw: 5, Gain: 1.5}} {
		bad := Manifest{SiteID: "ze", ManifestID: "x", Mode: ModeShadow, PCC: &p}
		if err := bad.ValidateForEdge("ze"); err == nil {
			t.Fatalf("%+v accepted", p)
		}
	}
	ok := Manifest{SiteID: "ze", ManifestID: "x", Mode: ModeShadow, PCC: &ManifestPCC{TargetKw: 0, DeadbandKw: 3}}
	if err := ok.ValidateForEdge("ze"); err != nil {
		t.Fatal(err)
	}
}
