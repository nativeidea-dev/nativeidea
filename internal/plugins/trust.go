package plugins

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/nsgo-dev/nsgo/nativeext"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
)

// TrustTier classifies the provenance and signature verification state of a plugin.
type TrustTier string

const (
	TrustOfficial          TrustTier = "official"
	TrustVerifiedCommunity TrustTier = "verified_community"
	TrustUnverifiedLocal   TrustTier = "unverified_local"
)

var (
	ErrUnsignedPlugin   = errors.New("plugins: unsigned plugin rejected (enable developer mode to allow unverified local plugins)")
	ErrInvalidSignature = errors.New("plugins: invalid Ed25519 signature")
	ErrTamperedPackage  = errors.New("plugins: package file digest mismatch or unexpected file")
	ErrUntrustedKey     = errors.New("plugins: publisher signing key is not registered in trusted marketplace registry")
)

// TrustPolicy governs Ed25519 signature verification and trust tier assignment.
type TrustPolicy struct {
	// OfficialKeys holds trusted NativeIDEA official Ed25519 public keys.
	OfficialKeys []ed25519.PublicKey

	// RegistryKeys holds optional marketplace countersigning Ed25519 public keys.
	RegistryKeys []ed25519.PublicKey

	// PublisherKeys binds publisher namespaces (<publisher>.*) to registered
	// Ed25519 public keys from the community marketplace index.
	PublisherKeys map[string][]ed25519.PublicKey

	// AllowUnverified permits unsigned or self-signed local plugins (developer mode).
	// Default false rejects unverified native code.
	AllowUnverified bool
}

// BuiltinOfficialPublicKey is the embedded default official NativeIDEA release
// public key (Base64: Kov9uDxzwjU+kR2Bt5HGTYNRphFP3t7RRSq3VbUeC0A=; can be
// augmented or overridden in TrustPolicy for tests).
var BuiltinOfficialPublicKey = ed25519.PublicKey{
	0x2a, 0x8b, 0xfd, 0xb8, 0x3c, 0x73, 0xc2, 0x35,
	0x3e, 0x91, 0x1d, 0x81, 0xb7, 0x91, 0xc6, 0x4d,
	0x83, 0x51, 0xa6, 0x11, 0x4f, 0xde, 0xde, 0xd1,
	0x45, 0x2a, 0xb7, 0x55, 0xb5, 0x1e, 0x0b, 0x40,
}

// DefaultTrustPolicy returns the default production policy with AllowUnverified=false.
func DefaultTrustPolicy() TrustPolicy {
	return TrustPolicy{
		OfficialKeys:  []ed25519.PublicKey{BuiltinOfficialPublicKey},
		PublisherKeys: make(map[string][]ed25519.PublicKey),
	}
}

// VerificationResult summarizes signature verification for a staged plugin dir.
type VerificationResult struct {
	Tier             TrustTier
	Signature        *pluginapi.PackageSignature
	RegistryVerified bool
}

// VerifyPluginDir validates SIGNATURE.json (when present), checks every file
// digest in dir, checks nativeext target SHA-256 consistency, and assigns a
// TrustTier according to policy.
func VerifyPluginDir(dir string, dm *DualManifest, policy TrustPolicy) (VerificationResult, error) {
	if dm == nil || dm.Plugin == nil {
		return VerificationResult{}, ErrInvalidPluginManifest
	}

	// If nativeext.yaml is present and declares the current target with a sha256,
	// verify the staged binary matches before doing anything else.
	if dm.NativeExt != nil {
		if target, _, ok := nativeext.CurrentTarget(); ok {
			if art, binPath, err := dm.NativeExt.ResolveTarget(target); err == nil && art.SHA256 != "" {
				if _, err := nativeext.VerifyFileSHA256(binPath, art.SHA256); err != nil {
					return VerificationResult{}, fmt.Errorf("%w: %v", ErrTamperedPackage, err)
				}
			}
		}
	}

	sigPath := filepath.Join(dir, pluginapi.SignatureFileName)
	rawSig, err := os.ReadFile(sigPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if !policy.AllowUnverified {
				return VerificationResult{}, ErrUnsignedPlugin
			}
			return VerificationResult{Tier: TrustUnverifiedLocal}, nil
		}
		return VerificationResult{}, err
	}

	var sig pluginapi.PackageSignature
	if err := json.Unmarshal(rawSig, &sig); err != nil {
		return VerificationResult{}, fmt.Errorf("%w: parse %s: %v", ErrInvalidSignature, pluginapi.SignatureFileName, err)
	}
	if sig.SchemaVersion != pluginapi.SignatureSchemaVersion {
		return VerificationResult{}, fmt.Errorf("%w: unsupported signature schema %d", ErrInvalidSignature, sig.SchemaVersion)
	}
	if sig.PluginID != dm.Plugin.ID || sig.Version != dm.Plugin.Version {
		return VerificationResult{}, fmt.Errorf("%w: signature metadata (%s@%s) does not match manifest (%s@%s)",
			ErrInvalidSignature, sig.PluginID, sig.Version, dm.Plugin.ID, dm.Plugin.Version)
	}

	// Verify exact file-set and SHA-256 digest match (detects tampering, missing, or extra files).
	actualFiles, err := pluginapi.HashDirectory(dir)
	if err != nil {
		return VerificationResult{}, fmt.Errorf("%w: %v", ErrTamperedPackage, err)
	}
	if len(actualFiles) != len(sig.Files) {
		return VerificationResult{}, fmt.Errorf("%w: file count mismatch (staged %d, signed %d)",
			ErrTamperedPackage, len(actualFiles), len(sig.Files))
	}
	for rel, actualHash := range actualFiles {
		wantHash, ok := sig.Files[rel]
		if !ok {
			return VerificationResult{}, fmt.Errorf("%w: unsigned file %q present in package", ErrTamperedPackage, rel)
		}
		if !strings.EqualFold(actualHash, strings.TrimSpace(wantHash)) {
			return VerificationResult{}, fmt.Errorf("%w: sha256 mismatch for %q", ErrTamperedPackage, rel)
		}
	}

	// Check optional registry signature.
	regVerified := false
	for _, regKey := range policy.RegistryKeys {
		if err := pluginapi.VerifyRegistrySignature(&sig, regKey); err == nil {
			regVerified = true
			break
		}
	}

	// 1. Check Official Ed25519 keys.
	for _, offKey := range policy.OfficialKeys {
		if err := pluginapi.VerifyPublisherSignature(&sig, offKey); err == nil {
			return VerificationResult{
				Tier:             TrustOfficial,
				Signature:        &sig,
				RegistryVerified: regVerified,
			}, nil
		}
	}

	// 2. Check VerifiedCommunity keys bound to the publisher namespace (<publisher>.*).
	if pubKeys := policy.PublisherKeys[dm.Plugin.Publisher]; len(pubKeys) > 0 {
		for _, k := range pubKeys {
			if err := pluginapi.VerifyPublisherSignature(&sig, k); err == nil {
				return VerificationResult{
					Tier:             TrustVerifiedCommunity,
					Signature:        &sig,
					RegistryVerified: regVerified,
				}, nil
			}
		}
	}

	// 3. If the signature carries an embedded publisher_public_key, verify its
	// cryptographic validity: a corrupted signature is ALWAYS rejected even in
	// developer mode; a valid self-signed key is permitted only when AllowUnverified.
	if strings.TrimSpace(sig.PublisherPublicKey) != "" {
		embeddedPub, err := pluginapi.DecodePublicKey(sig.PublisherPublicKey)
		if err != nil {
			return VerificationResult{}, fmt.Errorf("%w: %v", ErrInvalidSignature, err)
		}
		if err := pluginapi.VerifyPublisherSignature(&sig, embeddedPub); err != nil {
			return VerificationResult{}, fmt.Errorf("%w: %v", ErrInvalidSignature, err)
		}
		if policy.AllowUnverified {
			return VerificationResult{
				Tier:             TrustUnverifiedLocal,
				Signature:        &sig,
				RegistryVerified: regVerified,
			}, nil
		}
		return VerificationResult{}, fmt.Errorf("%w: publisher %q key not trusted", ErrUntrustedKey, dm.Plugin.Publisher)
	}

	return VerificationResult{}, ErrInvalidSignature
}
