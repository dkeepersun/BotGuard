// Package releasesign implements offline Ed25519 release signing and
// verification for BotGuard checksum manifests, binding the release version tag
// to prevent downgrade or cross-tag replay of an older signed checksums.txt.
package releasesign

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
)

const (
	// SchemeHeader is the domain-separation prefix of the signed payload.
	SchemeHeader = "botguard-release-v1"
	// SigningKeyEnv is the environment variable holding the private signing key(s).
	SigningKeyEnv = "BOTGUARD_RELEASE_SIGNING_KEY"
	// PubKeyEnv is the environment variable holding trusted public key(s).
	PubKeyEnv = "BOTGUARD_RELEASE_PUBKEY"
	// DefaultKeyID is used by keygen when -id is omitted.
	DefaultKeyID = "rel2026"

	// MaxChecksumsBytes bounds checksums.txt reads during CLI verification.
	MaxChecksumsBytes = 1 << 20
	// MaxSignatureBytes bounds checksums.txt.sig reads.
	MaxSignatureBytes = 64 << 10
)

var (
	ErrMalformedSignature = errors.New("签名文件格式错误")
	ErrVersionMismatch    = errors.New("签名版本不匹配")
	ErrUntrustedKey       = errors.New("没有匹配的受信任公钥")
	ErrSignatureInvalid   = errors.New("Ed25519 签名校验失败")
)

var (
	keyIDPattern      = regexp.MustCompile(`^[A-Za-z0-9._-]{1,32}$`)
	versionTagPattern = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$`)
)

// PublicKey is a named Ed25519 public key (<key_id>:<base64_32_bytes>).
type PublicKey struct {
	ID  string
	Key ed25519.PublicKey
}

// String formats the public key as <key_id>:<base64>.
func (k PublicKey) String() string {
	return k.ID + ":" + base64.StdEncoding.EncodeToString(k.Key)
}

// PrivateKey is a named Ed25519 private key.
type PrivateKey struct {
	ID  string
	Key ed25519.PrivateKey
}

// String redacts secret key material if a PrivateKey is accidentally formatted.
func (k PrivateKey) String() string {
	return k.ID + ":[REDACTED]"
}

// GoString redacts secret key material in %#v formatting.
func (k PrivateKey) GoString() string {
	return k.String()
}

// Public derives the corresponding named PublicKey.
func (k PrivateKey) Public() PublicKey {
	pub := make(ed25519.PublicKey, ed25519.PublicKeySize)
	copy(pub, k.Key[ed25519.SeedSize:])
	return PublicKey{ID: k.ID, Key: pub}
}

// FormatPrivateKey encodes k as <key_id>:<base64_seed> for keygen output.
func FormatPrivateKey(k PrivateKey) string {
	return k.ID + ":" + base64.StdEncoding.EncodeToString(k.Key.Seed())
}

// ValidKeyID reports whether id matches [A-Za-z0-9._-]{1,32}.
func ValidKeyID(id string) bool {
	return keyIDPattern.MatchString(id)
}

// ValidVersionTag reports whether tag matches vX.Y.Z or vX.Y.Z-prerelease.
func ValidVersionTag(tag string) bool {
	return versionTagPattern.MatchString(tag)
}

// GenerateKey generates a new Ed25519 release signing keypair with keyID
// (defaulting to DefaultKeyID when empty).
func GenerateKey(keyID string) (PublicKey, PrivateKey, error) {
	if keyID == "" {
		keyID = DefaultKeyID
	}
	if !ValidKeyID(keyID) {
		return PublicKey{}, PrivateKey{}, fmt.Errorf("密钥 ID 格式错误（应为 1–32 位字母、数字、._-）：%q", keyID)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return PublicKey{}, PrivateKey{}, fmt.Errorf("生成 Ed25519 密钥失败：%w", err)
	}
	return PublicKey{ID: keyID, Key: pub}, PrivateKey{ID: keyID, Key: priv}, nil
}

func decodeBase64(s string) ([]byte, error) {
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.RawStdEncoding.DecodeString(s)
}

// ParsePublicKey parses a single <key_id>:<base64_pubkey> entry.
func ParsePublicKey(entry string) (PublicKey, error) {
	id, rawB64, ok := strings.Cut(strings.TrimSpace(entry), ":")
	if !ok || !ValidKeyID(id) || rawB64 == "" {
		return PublicKey{}, fmt.Errorf("公钥格式错误（应为 <id>:<base64>）：%q", entry)
	}
	raw, err := decodeBase64(rawB64)
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return PublicKey{}, fmt.Errorf("公钥 %q 解码失败：长度必须为 %d 字节", id, ed25519.PublicKeySize)
	}
	return PublicKey{ID: id, Key: ed25519.PublicKey(raw)}, nil
}

// splitKeyEntries splits comma- or newline-separated key specs while ignoring
// blank lines and '#' comment lines (so key files and env vars use one parser).
func splitKeyEntries(spec string) []string {
	var entries []string
	lines := strings.Split(strings.ReplaceAll(spec, "\r\n", "\n"), "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		for _, part := range strings.Split(line, ",") {
			part = strings.TrimSpace(part)
			if part != "" {
				entries = append(entries, part)
			}
		}
	}
	return entries
}

// ParsePublicKeys parses one or more trusted public keys separated by commas or
// newlines. Duplicate key IDs with different key material are rejected.
func ParsePublicKeys(spec string) ([]PublicKey, error) {
	parts := splitKeyEntries(spec)
	if len(parts) == 0 {
		return nil, errors.New("未提供任何发布公钥")
	}
	seen := make(map[string]ed25519.PublicKey, len(parts))
	out := make([]PublicKey, 0, len(parts))
	for _, part := range parts {
		pk, err := ParsePublicKey(part)
		if err != nil {
			return nil, err
		}
		if prev, exists := seen[pk.ID]; exists {
			if !bytes.Equal(prev, pk.Key) {
				return nil, fmt.Errorf("公钥 ID %q 重复且密钥内容不一致", pk.ID)
			}
			continue
		}
		seen[pk.ID] = pk.Key
		out = append(out, pk)
	}
	return out, nil
}

// ParsePrivateKey parses a <key_id>:<base64_privkey> entry (accepting either a
// 32-byte Ed25519 seed or a 64-byte Ed25519 private key).
func ParsePrivateKey(entry string) (PrivateKey, error) {
	id, rawB64, ok := strings.Cut(strings.TrimSpace(entry), ":")
	if !ok || !ValidKeyID(id) || rawB64 == "" {
		return PrivateKey{}, errors.New("签名私钥格式错误（应为 <id>:<base64>）")
	}
	raw, err := decodeBase64(rawB64)
	if err != nil {
		return PrivateKey{}, fmt.Errorf("签名私钥 %q Base64 解码失败", id)
	}
	switch len(raw) {
	case ed25519.SeedSize:
		return PrivateKey{ID: id, Key: ed25519.NewKeyFromSeed(raw)}, nil
	case ed25519.PrivateKeySize:
		derived := ed25519.NewKeyFromSeed(raw[:ed25519.SeedSize])
		if !bytes.Equal(derived, raw) {
			return PrivateKey{}, fmt.Errorf("签名私钥 %q 的公钥部分与种子不匹配", id)
		}
		return PrivateKey{ID: id, Key: derived}, nil
	default:
		return PrivateKey{}, fmt.Errorf("签名私钥 %q 长度错误：应为 32 或 64 字节", id)
	}
}

// ParsePrivateKeys parses one or more signing private keys separated by commas
// or newlines (supporting dual-signing during key rotation).
func ParsePrivateKeys(spec string) ([]PrivateKey, error) {
	parts := splitKeyEntries(spec)
	if len(parts) == 0 {
		return nil, errors.New("未提供签名私钥")
	}
	seen := make(map[string]bool, len(parts))
	out := make([]PrivateKey, 0, len(parts))
	for _, part := range parts {
		k, err := ParsePrivateKey(part)
		if err != nil {
			return nil, err
		}
		if seen[k.ID] {
			return nil, fmt.Errorf("签名私钥 ID %q 重复", k.ID)
		}
		seen[k.ID] = true
		out = append(out, k)
	}
	return out, nil
}

// CanonicalPayload builds the version-bound message signed by release keys:
//
//	"botguard-release-v1\n" + versionTag + "\n" + checksums
func CanonicalPayload(versionTag string, checksums []byte) ([]byte, error) {
	if !ValidVersionTag(versionTag) {
		return nil, fmt.Errorf("版本号格式无效（应为 vX.Y.Z）：%q", versionTag)
	}
	if len(checksums) == 0 {
		return nil, errors.New("checksums 内容不能为空")
	}
	prefix := SchemeHeader + "\n" + versionTag + "\n"
	buf := make([]byte, len(prefix)+len(checksums))
	copy(buf, prefix)
	copy(buf[len(prefix):], checksums)
	return buf, nil
}

// Sign signs checksums bound to versionTag with one or more private keys and
// returns the formatted checksums.txt.sig contents.
func Sign(versionTag string, checksums []byte, keys ...PrivateKey) ([]byte, error) {
	if len(keys) == 0 {
		return nil, errors.New("至少需要一把签名私钥")
	}
	payload, err := CanonicalPayload(versionTag, checksums)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(keys))
	var b strings.Builder
	b.WriteString("# " + SchemeHeader + "\n")
	b.WriteString("version=" + versionTag + "\n")
	for _, k := range keys {
		if !ValidKeyID(k.ID) {
			return nil, fmt.Errorf("签名私钥 ID 格式无效：%q", k.ID)
		}
		if len(k.Key) != ed25519.PrivateKeySize {
			return nil, fmt.Errorf("签名私钥 %q 长度无效", k.ID)
		}
		if seen[k.ID] {
			return nil, fmt.Errorf("签名私钥 ID %q 重复", k.ID)
		}
		seen[k.ID] = true
		sig := ed25519.Sign(k.Key, payload)
		b.WriteString("ed25519:")
		b.WriteString(k.ID)
		b.WriteByte(':')
		b.WriteString(base64.StdEncoding.EncodeToString(sig))
		b.WriteByte('\n')
	}
	return []byte(b.String()), nil
}

type sigEntry struct {
	keyID string
	sig   []byte
}

// Verify checks sigFile against checksums and expectedVersionTag using trusted
// public keys. It returns the first matched trusted key ID on success.
func Verify(expectedVersionTag string, checksums, sigFile []byte, trusted []PublicKey) (string, error) {
	if !ValidVersionTag(expectedVersionTag) {
		return "", fmt.Errorf("期望版本号格式无效（应为 vX.Y.Z）：%q", expectedVersionTag)
	}
	if len(checksums) == 0 {
		return "", errors.New("checksums.txt 为空")
	}
	if len(trusted) == 0 {
		return "", errors.New("未配置受信任的发布公钥")
	}
	if len(sigFile) == 0 {
		return "", fmt.Errorf("%w：签名文件为空", ErrMalformedSignature)
	}
	if len(sigFile) > MaxSignatureBytes {
		return "", fmt.Errorf("%w：签名文件超过大小上限", ErrMalformedSignature)
	}

	trustedMap := make(map[string]ed25519.PublicKey, len(trusted))
	for _, tk := range trusted {
		if !ValidKeyID(tk.ID) || len(tk.Key) != ed25519.PublicKeySize {
			return "", fmt.Errorf("受信任公钥 %q 无效", tk.ID)
		}
		if prev, exists := trustedMap[tk.ID]; exists && !bytes.Equal(prev, tk.Key) {
			return "", fmt.Errorf("受信任公钥 ID %q 冲突", tk.ID)
		}
		trustedMap[tk.ID] = tk.Key
	}

	var (
		fileVersion string
		hasVersion  bool
		entries     []sigEntry
		seenSigIDs  = make(map[string]bool)
	)
	lines := strings.Split(strings.ReplaceAll(string(sigFile), "\r\n", "\n"), "\n")
	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if v, ok := strings.CutPrefix(line, "version="); ok {
			if hasVersion {
				return "", fmt.Errorf("%w：重复的 version 行", ErrMalformedSignature)
			}
			if !ValidVersionTag(v) {
				return "", fmt.Errorf("%w：无效的 version 值 %q", ErrMalformedSignature, v)
			}
			fileVersion = v
			hasVersion = true
			continue
		}
		if rest, ok := strings.CutPrefix(line, "ed25519:"); ok {
			id, sigB64, ok := strings.Cut(rest, ":")
			if !ok || !ValidKeyID(id) || sigB64 == "" {
				return "", fmt.Errorf("%w：无效的签名行", ErrMalformedSignature)
			}
			if seenSigIDs[id] {
				return "", fmt.Errorf("%w：密钥 ID %q 在签名文件中重复出现", ErrMalformedSignature, id)
			}
			sigBytes, err := decodeBase64(sigB64)
			if err != nil || len(sigBytes) != ed25519.SignatureSize {
				return "", fmt.Errorf("%w：密钥 %q 的签名长度无效", ErrMalformedSignature, id)
			}
			seenSigIDs[id] = true
			entries = append(entries, sigEntry{keyID: id, sig: sigBytes})
			continue
		}
		return "", fmt.Errorf("%w：无法识别的行 %q", ErrMalformedSignature, line)
	}

	if !hasVersion {
		return "", fmt.Errorf("%w：缺少 version 行", ErrMalformedSignature)
	}
	if len(entries) == 0 {
		return "", fmt.Errorf("%w：缺少 ed25519 签名行", ErrMalformedSignature)
	}
	if fileVersion != expectedVersionTag {
		return "", fmt.Errorf("%w：签名文件绑定版本为 %s，当前校验版本为 %s", ErrVersionMismatch, fileVersion, expectedVersionTag)
	}

	payload, err := CanonicalPayload(expectedVersionTag, checksums)
	if err != nil {
		return "", err
	}

	matchedID := ""
	for _, entry := range entries {
		pub, ok := trustedMap[entry.keyID]
		if !ok {
			continue
		}
		if !ed25519.Verify(pub, payload, entry.sig) {
			return "", fmt.Errorf("%w：密钥 %q 验签未通过（文件已被篡改或签名不匹配）", ErrSignatureInvalid, entry.keyID)
		}
		if matchedID == "" {
			matchedID = entry.keyID
		}
	}
	if matchedID == "" {
		return "", fmt.Errorf("%w：签名文件包含的密钥均不在受信任列表中", ErrUntrustedKey)
	}
	return matchedID, nil
}

func readBoundedFile(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("文件 %s 超过大小上限（%d 字节）", path, maxBytes)
	}
	return data, nil
}

// RunVerifyCLI executes release signature verification for `botguard-ctl verify-release`
// and `tools/releasesign verify`, returning exit code 0 on valid signature, 2 on
// CLI usage error, or 1 on IO/verification error.
func RunVerifyCLI(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("verify-release", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var (
		versionTag string
		filePath   string
		inPath     string
		sigPath    string
		pubKeySpec string
		pubKeyFile string
	)
	fs.StringVar(&versionTag, "version", "", "期望的版本标签（例如 v0.9.0）")
	fs.StringVar(&filePath, "file", "", "checksums.txt 文件路径")
	fs.StringVar(&inPath, "in", "", "checksums.txt 文件路径（同 -file）")
	fs.StringVar(&sigPath, "sig", "", "checksums.txt.sig 签名文件路径")
	fs.StringVar(&pubKeySpec, "pubkey", "", "受信任公钥（id:base64，多个用逗号分隔）")
	fs.StringVar(&pubKeyFile, "pubkey-file", "", "受信任公钥文件路径")

	printUsage := func() {
		fmt.Fprintln(stderr, "用法：verify-release -version vX.Y.Z -file checksums.txt -sig checksums.txt.sig -pubkey <id:base64[,...]>")
	}

	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help" || args[0] == "help") {
		printUsage()
		return 0
	}
	if err := fs.Parse(args); err != nil {
		fmt.Fprintf(stderr, "错误: 参数解析失败：%v\n", err)
		printUsage()
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "错误: 多余的位置参数：%s\n", strings.Join(fs.Args(), " "))
		printUsage()
		return 2
	}

	if filePath != "" && inPath != "" && filePath != inPath {
		fmt.Fprintln(stderr, "错误: -file 与 -in 不能同时指定不同的文件")
		return 2
	}
	targetFile := filePath
	if targetFile == "" {
		targetFile = inPath
	}
	if sigPath == "" && targetFile != "" {
		sigPath = targetFile + ".sig"
	}

	var specs []string
	if strings.TrimSpace(pubKeySpec) != "" {
		specs = append(specs, pubKeySpec)
	}
	if strings.TrimSpace(pubKeyFile) != "" {
		rawKeyFile, err := readBoundedFile(pubKeyFile, MaxSignatureBytes)
		if err != nil {
			fmt.Fprintf(stderr, "错误: 读取公钥文件失败：%v\n", err)
			return 1
		}
		specs = append(specs, string(rawKeyFile))
	}
	if len(specs) == 0 && getenv != nil {
		if envSpec := strings.TrimSpace(getenv(PubKeyEnv)); envSpec != "" {
			specs = append(specs, envSpec)
		}
	}

	if versionTag == "" || targetFile == "" || sigPath == "" || len(specs) == 0 {
		fmt.Fprintln(stderr, "错误: 缺少必填参数（需要 -version、-file/-in、-sig 和 -pubkey）")
		printUsage()
		return 2
	}

	trusted, err := ParsePublicKeys(strings.Join(specs, "\n"))
	if err != nil {
		fmt.Fprintf(stderr, "错误: 公钥配置无效：%v\n", err)
		return 2
	}
	checksums, err := readBoundedFile(targetFile, MaxChecksumsBytes)
	if err != nil {
		fmt.Fprintf(stderr, "错误: 读取校验和文件失败：%v\n", err)
		return 1
	}
	sigBytes, err := readBoundedFile(sigPath, MaxSignatureBytes)
	if err != nil {
		fmt.Fprintf(stderr, "错误: 读取签名文件失败：%v\n", err)
		return 1
	}

	keyID, err := Verify(versionTag, checksums, sigBytes, trusted)
	if err != nil {
		fmt.Fprintf(stderr, "错误: 发布包签名校验未通过：%v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "发布签名校验通过（版本 %s，密钥 %s）\n", versionTag, keyID)
	return 0
}
