package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"testing"
)

func newARMAssetFixture(t *testing.T, platform Platform) *releaseFixture {
	t.Helper()

	f := newReleaseFixture(t)
	archive := makeTarGz(t, "lele", []byte("#!/bin/sh\necho lele 9.9.9\n"))
	sum := sha256.Sum256(archive)

	f.Platform = platform
	f.Archive = archive
	f.Checksums = fmt.Appendf(nil, "%s  %s\n", hex.EncodeToString(sum[:]), ArchiveName(platform))
	return f
}

func downloadForPlatform(t *testing.T, f *releaseFixture, platform Platform) (*DownloadResult, error) {
	t.Helper()

	publicKey, privateKey := testSigningKeys(t)
	f.sign(privateKey)
	srv := f.serve(t)

	d := newTestDownloader(publicKey)
	d.platform = func() (Platform, error) { return platform, nil }

	result, err := d.Download(context.Background(), f.release(srv), nil)
	if err == nil {
		t.Cleanup(func() { _ = os.RemoveAll(result.TempDir) })
	}
	return result, err
}

func TestPlatformForThirtyTwoBitARMUsesThePublishedAssetName(t *testing.T) {
	tests := []struct {
		name  string
		goos  string
		goarm string
		want  string
	}{
		{name: "release build without GOARM", goos: "linux", goarm: "", want: "armv6"},
		{name: "explicit GOARM", goos: "linux", goarm: "7", want: "armv7"},
		{name: "exported GOARM 5", goos: "linux", goarm: "5", want: "armv5"},
		{name: "freebsd without GOARM", goos: "freebsd", goarm: "", want: "armv6"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p, err := platformFor(tc.goos, "arm", tc.goarm)
			if err != nil {
				t.Fatalf("platformFor: %v", err)
			}
			if p.Arch != tc.want {
				t.Errorf("arch = %q, want %q: GOARM is a build-time variable and is absent from a released binary's environment, so the default must match the asset goreleaser publishes", p.Arch, tc.want)
			}
		})
	}
}

func TestPlatformForNonARMTargetsIsUnchanged(t *testing.T) {
	tests := []struct {
		goarch string
		want   string
	}{
		{goarch: "amd64", want: "x86_64"},
		{goarch: "386", want: "i386"},
		{goarch: "arm64", want: "arm64"},
		{goarch: "riscv64", want: "riscv64"},
	}

	for _, tc := range tests {
		p, err := platformFor("linux", tc.goarch, "")
		if err != nil {
			t.Fatalf("platformFor(%q): %v", tc.goarch, err)
		}
		if p.Arch != tc.want {
			t.Errorf("arch for %s = %q, want %q", tc.goarch, p.Arch, tc.want)
		}
	}

	if _, err := platformFor("plan9", "amd64", ""); err == nil {
		t.Error("unsupported OS should still be rejected")
	}
	if _, err := platformFor("linux", "wasm", ""); err == nil {
		t.Error("unsupported architecture should still be rejected")
	}
}

func TestArchiveCandidatesCoverTheThirtyTwoBitARMfamily(t *testing.T) {
	tests := []struct {
		arch string
		want []string
	}{
		{
			arch: "armv6",
			want: []string{"lele_Linux_armv6.tar.gz", "lele_Linux_armv7.tar.gz", "lele_Linux_arm.tar.gz"},
		},
		{
			arch: "armv7",
			want: []string{"lele_Linux_armv7.tar.gz", "lele_Linux_armv6.tar.gz", "lele_Linux_arm.tar.gz"},
		},
		{
			arch: "arm",
			want: []string{"lele_Linux_arm.tar.gz", "lele_Linux_armv6.tar.gz", "lele_Linux_armv7.tar.gz"},
		},
		{
			arch: "armv5",
			want: []string{"lele_Linux_armv5.tar.gz", "lele_Linux_armv6.tar.gz", "lele_Linux_armv7.tar.gz", "lele_Linux_arm.tar.gz"},
		},
	}

	for _, tc := range tests {
		got := ArchiveCandidates(Platform{OS: "Linux", Arch: tc.arch})
		if strings.Join(got, ",") != strings.Join(tc.want, ",") {
			t.Errorf("ArchiveCandidates(arm %s) = %v, want %v", tc.arch, got, tc.want)
		}
	}

	if got := ArchiveCandidates(Platform{OS: "Linux", Arch: "x86_64"}); len(got) != 1 || got[0] != "lele_Linux_x86_64.tar.gz" {
		t.Errorf("ArchiveCandidates(x86_64) = %v, want only lele_Linux_x86_64.tar.gz", got)
	}
}

func TestDownloadPicksArmv6AssetOnThirtyTwoBitARM(t *testing.T) {
	f := newARMAssetFixture(t, Platform{OS: "Linux", Arch: "armv6"})

	result, err := downloadForPlatform(t, f, Platform{OS: "Linux", Arch: "armv7"})
	if err != nil {
		t.Fatalf("Download on linux/arm failed: %v: a release that ships only lele_Linux_armv6.tar.gz must still be installable", err)
	}
	if !strings.HasSuffix(strings.TrimSuffix(result.ArchivePath, ".tar.gz"), "lele_Linux_armv6") {
		t.Errorf("downloaded archive %q, want the armv6 asset", result.ArchivePath)
	}
}

func TestDownloadPicksArmv7AssetWhenThatIsWhatTheReleaseShips(t *testing.T) {
	f := newARMAssetFixture(t, Platform{OS: "Linux", Arch: "armv7"})

	if _, err := downloadForPlatform(t, f, Platform{OS: "Linux", Arch: "armv6"}); err != nil {
		t.Fatalf("Download with only an armv7 asset failed: %v", err)
	}
}

func TestDownloadPicksTheArmv6AssetForAnExportedGOARM5(t *testing.T) {
	platform, err := platformFor("linux", "arm", "5")
	if err != nil {
		t.Fatalf("platformFor(linux, arm, GOARM=5): %v", err)
	}

	f := newARMAssetFixture(t, Platform{OS: "Linux", Arch: "armv6"})

	result, err := downloadForPlatform(t, f, platform)
	if err != nil {
		t.Fatalf("Download on linux/arm with GOARM=5 failed: %v; the only published 32-bit ARM asset is lele_Linux_armv6.tar.gz, so a GOARM the release does not ship must still fall back to the family", err)
	}
	if !strings.HasSuffix(strings.TrimSuffix(result.ArchivePath, ".tar.gz"), "lele_Linux_armv6") {
		t.Errorf("downloaded archive %q, want the armv6 asset", result.ArchivePath)
	}
}

func TestDownloadWithoutAnyARMAssetStillFails(t *testing.T) {
	f := newARMAssetFixture(t, Platform{OS: "Linux", Arch: "arm64"})

	_, err := downloadForPlatform(t, f, Platform{OS: "Linux", Arch: "armv6"})
	if err == nil {
		t.Fatal("expected an error when the release ships no 32-bit ARM asset")
	}
	if !strings.Contains(err.Error(), "no asset for this platform") {
		t.Errorf("error = %v, want a missing-asset error", err)
	}
}
