// oci-grabber: keeps trying to launch an Oracle Cloud Always Free instance
// until capacity frees up, then prints its public IP and exits.
//
// Auth: uses your ~/.oci/config (API key), same as the OCI CLI.
// Everything else is auto-discovered; override with env vars (see README).
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math/rand"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/core"
	"github.com/oracle/oci-go-sdk/v65/identity"
)

type target struct {
	shape  string
	ocpus  float32
	memGB  float32
	flex   bool
	image  string
	imName string
}

func env(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func envF(k string, def float32) float32 {
	if v := os.Getenv(k); v != "" {
		if f, err := strconv.ParseFloat(v, 32); err == nil {
			return float32(f)
		}
	}
	return def
}

func main() {
	log.SetFlags(log.LstdFlags)
	ctx := context.Background()

	var cfg common.ConfigurationProvider
	if p := os.Getenv("OCI_CONFIG_FILE"); p != "" {
		c, err := common.ConfigurationProviderFromFileWithProfile(p, env("OCI_PROFILE", "DEFAULT"), "")
		must(err)
		cfg = c
	} else {
		cfg = common.DefaultConfigProvider()
	}
	tenancy, err := cfg.TenancyOCID()
	must(err)
	compartment := env("COMPARTMENT_ID", tenancy)
	region, _ := cfg.Region()

	compute, err := core.NewComputeClientWithConfigurationProvider(cfg)
	must(err)
	vnet, err := core.NewVirtualNetworkClientWithConfigurationProvider(cfg)
	must(err)
	idc, err := identity.NewIdentityClientWithConfigurationProvider(cfg)
	must(err)

	name := env("INSTANCE_NAME", "free-vps")
	sshKey := loadSSHKey()

	// Don't create a duplicate if one already exists.
	if id := existingInstance(ctx, compute, compartment, name); id != "" {
		log.Printf("instance %q already exists (%s) — nothing to do", name, id)
		printIP(ctx, compute, vnet, compartment, id)
		return
	}

	ads := availabilityDomains(ctx, idc, tenancy)
	subnet := env("SUBNET_ID", "")
	if subnet == "" {
		subnet = findPublicSubnet(ctx, vnet, compartment)
	}

	osVer := env("UBUNTU_VERSION", "26.04")
	var targets []target
	for _, s := range strings.Split(env("SHAPES", "VM.Standard.A1.Flex,VM.Standard.E2.1.Micro"), ",") {
		s = strings.TrimSpace(s)
		t := target{shape: s, flex: strings.HasSuffix(s, ".Flex")}
		if t.flex {
			t.ocpus = envF("OCPUS", 1)
			t.memGB = envF("MEMORY_GB", 6)
		}
		t.image = env("IMAGE_ID", "")
		if t.image == "" {
			t.image, t.imName = findImage(ctx, compute, compartment, s, osVer)
		}
		targets = append(targets, t)
	}

	log.Printf("region=%s ADs=%v subnet=%s", region, ads, short(subnet))
	for _, t := range targets {
		log.Printf("target %s (ocpus=%v mem=%vGB) image=%s", t.shape, t.ocpus, t.memGB, t.imName)
	}

	base := time.Duration(envF("INTERVAL_SEC", 60)) * time.Second
	wait := base
	// One launch call per tick, round-robin over (AD, shape). Back-to-back calls
	// trip OCI's LaunchInstance throttle, so the second shape only ever saw 429s.
	type slot struct {
		ad string
		t  target
	}
	var slots []slot
	for _, ad := range ads {
		for _, t := range targets {
			slots = append(slots, slot{ad, t})
		}
	}
	attempt := 0
	for {
		s := slots[attempt%len(slots)]
		attempt++
		ad, t := s.ad, s.t
		id, err := launch(ctx, compute, compartment, ad, subnet, name, sshKey, t)
		if err == nil {
			log.Printf("✅ launched %s in %s: %s", t.shape, ad, id)
			ip := printIP(ctx, compute, vnet, compartment, id)
			notify(fmt.Sprintf("OCI free instance created: %s (%s) IP %s", name, t.shape, ip))
			return
		}
		var se common.ServiceError
		if errors.As(err, &se) {
			code := se.GetHTTPStatusCode()
			msg := se.GetMessage()
			switch {
			case code == 429:
				wait = minDur(wait*2, 10*time.Minute)
				log.Printf("#%d %s: rate limited, backing off to %s", attempt, t.shape, wait)
			case code == 500 && strings.Contains(strings.ToLower(msg), "capacity"):
				log.Printf("#%d %s @ %s: out of capacity", attempt, t.shape, shortAD(ad))
				wait = base
			case code == 400 && strings.Contains(msg, "LimitExceeded"), strings.Contains(msg, "limit"):
				log.Printf("#%d %s: limit reached (%s) — skipping", attempt, t.shape, msg)
			case code == 401 || code == 404:
				log.Fatalf("auth/config error (%d): %s", code, msg)
			default:
				log.Printf("#%d %s: %d %s", attempt, t.shape, code, msg)
			}
		} else {
			log.Printf("#%d %s: %v", attempt, t.shape, err)
		}
		jitter := time.Duration(rand.Int63n(int64(base / 4)))
		time.Sleep(wait + jitter)
	}
}

func launch(ctx context.Context, c core.ComputeClient, comp, ad, subnet, name, key string, t target) (string, error) {
	d := core.LaunchInstanceDetails{
		AvailabilityDomain: common.String(ad),
		CompartmentId:      common.String(comp),
		Shape:              common.String(t.shape),
		DisplayName:        common.String(name),
		SourceDetails:      core.InstanceSourceViaImageDetails{ImageId: common.String(t.image)},
		CreateVnicDetails: &core.CreateVnicDetails{
			SubnetId:       common.String(subnet),
			AssignPublicIp: common.Bool(true),
		},
		Metadata: map[string]string{"ssh_authorized_keys": key},
	}
	if t.flex {
		d.ShapeConfig = &core.LaunchInstanceShapeConfigDetails{
			Ocpus:       common.Float32(t.ocpus),
			MemoryInGBs: common.Float32(t.memGB),
		}
	}
	r, err := c.LaunchInstance(ctx, core.LaunchInstanceRequest{LaunchInstanceDetails: d})
	if err != nil {
		return "", err
	}
	return *r.Id, nil
}

func existingInstance(ctx context.Context, c core.ComputeClient, comp, name string) string {
	r, err := c.ListInstances(ctx, core.ListInstancesRequest{CompartmentId: common.String(comp), DisplayName: common.String(name)})
	must(err)
	for _, i := range r.Items {
		if i.LifecycleState != core.InstanceLifecycleStateTerminated && i.LifecycleState != core.InstanceLifecycleStateTerminating {
			return *i.Id
		}
	}
	return ""
}

func availabilityDomains(ctx context.Context, c identity.IdentityClient, tenancy string) []string {
	if v := os.Getenv("AVAILABILITY_DOMAIN"); v != "" {
		return []string{v}
	}
	r, err := c.ListAvailabilityDomains(ctx, identity.ListAvailabilityDomainsRequest{CompartmentId: common.String(tenancy)})
	must(err)
	var out []string
	for _, a := range r.Items {
		out = append(out, *a.Name)
	}
	if len(out) == 0 {
		log.Fatal("no availability domains found")
	}
	return out
}

func findPublicSubnet(ctx context.Context, c core.VirtualNetworkClient, comp string) string {
	r, err := c.ListSubnets(ctx, core.ListSubnetsRequest{CompartmentId: common.String(comp)})
	must(err)
	for _, s := range r.Items {
		if s.LifecycleState == core.SubnetLifecycleStateAvailable && s.ProhibitPublicIpOnVnic != nil && !*s.ProhibitPublicIpOnVnic {
			log.Printf("using subnet %q", deref(s.DisplayName))
			return *s.Id
		}
	}
	log.Fatal("no public subnet found — create a VCN with a public subnet, or set SUBNET_ID")
	return ""
}

func findImage(ctx context.Context, c core.ComputeClient, comp, shape, ver string) (string, string) {
	r, err := c.ListImages(ctx, core.ListImagesRequest{
		CompartmentId:   common.String(comp),
		OperatingSystem: common.String("Canonical Ubuntu"),
		Shape:           common.String(shape),
		SortBy:          core.ListImagesSortByTimecreated,
		SortOrder:       core.ListImagesSortOrderDesc,
	})
	must(err)
	// Prefer Minimal, fall back to full image of the same version.
	for _, wantMinimal := range []bool{true, false} {
		for _, im := range r.Items {
			v := deref(im.OperatingSystemVersion)
			if !strings.HasPrefix(v, ver) {
				continue
			}
			if strings.Contains(v, "Minimal") == wantMinimal {
				return *im.Id, deref(im.DisplayName)
			}
		}
	}
	log.Fatalf("no Ubuntu %s image found for %s — set UBUNTU_VERSION or IMAGE_ID", ver, shape)
	return "", ""
}

func printIP(ctx context.Context, c core.ComputeClient, v core.VirtualNetworkClient, comp, id string) string {
	for i := 0; i < 60; i++ {
		ins, err := c.GetInstance(ctx, core.GetInstanceRequest{InstanceId: common.String(id)})
		if err == nil && ins.LifecycleState == core.InstanceLifecycleStateRunning {
			att, err := c.ListVnicAttachments(ctx, core.ListVnicAttachmentsRequest{CompartmentId: common.String(comp), InstanceId: common.String(id)})
			if err == nil && len(att.Items) > 0 && att.Items[0].VnicId != nil {
				vn, err := v.GetVnic(ctx, core.GetVnicRequest{VnicId: att.Items[0].VnicId})
				if err == nil && vn.PublicIp != nil {
					log.Printf("public IP: %s  →  ssh ubuntu@%s", *vn.PublicIp, *vn.PublicIp)
					return *vn.PublicIp
				}
			}
		}
		time.Sleep(10 * time.Second)
	}
	log.Printf("instance %s created; IP not ready yet — check the console", id)
	return "pending"
}

func loadSSHKey() string {
	if k := os.Getenv("SSH_PUBLIC_KEY"); k != "" {
		return k
	}
	p := os.Getenv("SSH_KEY_FILE")
	if p == "" {
		home, _ := os.UserHomeDir()
		p = filepath.Join(home, ".ssh", "id_ed25519.pub")
	}
	b, err := os.ReadFile(p)
	if err != nil {
		log.Fatalf("no SSH key: set SSH_PUBLIC_KEY or SSH_KEY_FILE (%v)", err)
	}
	return strings.TrimSpace(string(b))
}

// Optional Telegram ping when it succeeds.
func notify(msg string) {
	tok, chat := os.Getenv("TELEGRAM_BOT_TOKEN"), os.Getenv("TELEGRAM_CHAT_ID")
	if tok == "" || chat == "" {
		return
	}
	resp, err := http.PostForm("https://api.telegram.org/bot"+tok+"/sendMessage", url.Values{"chat_id": {chat}, "text": {msg}})
	if err == nil {
		resp.Body.Close()
	}
}

func must(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
func short(s string) string {
	if len(s) > 24 {
		return "…" + s[len(s)-12:]
	}
	return s
}
func shortAD(s string) string {
	if i := strings.LastIndex(s, "-AD-"); i >= 0 {
		return s[i+1:]
	}
	return s
}
func minDur(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}
