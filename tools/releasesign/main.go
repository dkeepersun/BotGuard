// Command releasesign manages offline Ed25519 release signing keys and signs or
// verifies version-bound checksums.txt manifests.
//
// Private keys are read exclusively from BOTGUARD_RELEASE_SIGNING_KEY so they
// never appear in process arguments or shell history.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/dkeepersun/BotGuard/internal/service/releasesign"
)

const usageText = `用法：go run ./tools/releasesign <命令> [参数]

命令：
  keygen [-id rel2026]
      生成一对 Ed25519 发布签名密钥（输出 id:base64 格式的公钥与私钥）

  pubkey
      从环境变量 BOTGUARD_RELEASE_SIGNING_KEY 导出对应的公钥（id:base64）

  sign -version vX.Y.Z -in dist/checksums.txt [-out dist/checksums.txt.sig]
      使用环境变量 BOTGUARD_RELEASE_SIGNING_KEY 对指定版本的 checksums.txt 签名
      （绝不接受命令行私钥参数，避免经 ps / shell 历史泄露）

  verify -version vX.Y.Z -in dist/checksums.txt -sig dist/checksums.txt.sig -pubkey <id:base64[,...]>
      校验 checksums.txt.sig 的版本绑定与 Ed25519 签名
`

func main() {
	os.Exit(run(os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
}

func run(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usageText)
		return 2
	}
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Fprint(stdout, usageText)
		return 0
	case "keygen":
		return runKeygen(args[1:], stdout, stderr)
	case "pubkey":
		return runPubkey(args[1:], getenv, stdout, stderr)
	case "sign":
		return runSign(args[1:], getenv, stdout, stderr)
	case "verify":
		return releasesign.RunVerifyCLI(args[1:], getenv, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "错误: 未知子命令 %q\n\n%s", args[0], usageText)
		return 2
	}
}

func runKeygen(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("keygen", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	id := fs.String("id", releasesign.DefaultKeyID, "密钥 ID")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 {
		fmt.Fprintln(stderr, "错误: 用法：releasesign keygen [-id rel2026]")
		return 2
	}
	pub, priv, err := releasesign.GenerateKey(*id)
	if err != nil {
		fmt.Fprintf(stderr, "错误: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "BOTGUARD_RELEASE_PUBKEY=%s\n", pub.String())
	fmt.Fprintf(stdout, "BOTGUARD_RELEASE_SIGNING_KEY=%s\n", releasesign.FormatPrivateKey(priv))
	return 0
}

func runPubkey(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		fmt.Fprintln(stderr, "错误: pubkey 不接受命令行参数，请设置环境变量 "+releasesign.SigningKeyEnv)
		return 2
	}
	raw := ""
	if getenv != nil {
		raw = strings.TrimSpace(getenv(releasesign.SigningKeyEnv))
	}
	if raw == "" {
		fmt.Fprintf(stderr, "错误: 未设置环境变量 %s\n", releasesign.SigningKeyEnv)
		return 1
	}
	privs, err := releasesign.ParsePrivateKeys(raw)
	if err != nil {
		fmt.Fprintf(stderr, "错误: %v\n", err)
		return 1
	}
	pubs := make([]string, 0, len(privs))
	for _, k := range privs {
		pubs = append(pubs, k.Public().String())
	}
	fmt.Fprintln(stdout, strings.Join(pubs, ","))
	return 0
}

func runSign(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	for _, a := range args {
		if a == "-key" || a == "--key" || strings.HasPrefix(a, "-key=") || strings.HasPrefix(a, "--key=") ||
			a == "-privkey" || a == "--privkey" || strings.HasPrefix(a, "-privkey=") || strings.HasPrefix(a, "--privkey=") {
			fmt.Fprintf(stderr, "错误: 禁止通过命令行传入私钥，请使用环境变量 %s\n", releasesign.SigningKeyEnv)
			return 2
		}
	}

	fs := flag.NewFlagSet("sign", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var (
		versionTag string
		inPath     string
		outPath    string
	)
	fs.StringVar(&versionTag, "version", "", "发布版本标签（例如 v0.9.0）")
	fs.StringVar(&inPath, "in", "", "待签名的 checksums.txt 路径")
	fs.StringVar(&outPath, "out", "", "输出的签名文件路径（默认为 <in>.sig）")

	if err := fs.Parse(args); err != nil || fs.NArg() > 0 {
		fmt.Fprintln(stderr, "错误: 用法：releasesign sign -version vX.Y.Z -in dist/checksums.txt [-out dist/checksums.txt.sig]")
		return 2
	}
	if versionTag == "" || inPath == "" {
		fmt.Fprintln(stderr, "错误: sign 需要 -version 与 -in 参数")
		return 2
	}
	if outPath == "" {
		outPath = inPath + ".sig"
	}

	rawKey := ""
	if getenv != nil {
		rawKey = strings.TrimSpace(getenv(releasesign.SigningKeyEnv))
	}
	if rawKey == "" {
		fmt.Fprintf(stderr, "错误: 未设置环境变量 %s\n", releasesign.SigningKeyEnv)
		return 1
	}
	privs, err := releasesign.ParsePrivateKeys(rawKey)
	if err != nil {
		fmt.Fprintf(stderr, "错误: 解析 %s 失败：%v\n", releasesign.SigningKeyEnv, err)
		return 1
	}

	checksums, err := os.ReadFile(inPath)
	if err != nil {
		fmt.Fprintf(stderr, "错误: 读取 %s 失败：%v\n", inPath, err)
		return 1
	}
	sigBytes, err := releasesign.Sign(versionTag, checksums, privs...)
	if err != nil {
		fmt.Fprintf(stderr, "错误: 生成签名失败：%v\n", err)
		return 1
	}

	tmpFile, err := os.CreateTemp(filepath.Dir(outPath), ".releasesign-*.tmp")
	if err != nil {
		fmt.Fprintf(stderr, "错误: 创建临时签名文件失败：%v\n", err)
		return 1
	}
	tmpName := tmpFile.Name()
	if _, err := tmpFile.Write(sigBytes); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpName)
		fmt.Fprintf(stderr, "错误: 写入签名文件失败：%v\n", err)
		return 1
	}
	if err := tmpFile.Chmod(0o644); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpName)
		fmt.Fprintf(stderr, "错误: 设置签名文件权限失败：%v\n", err)
		return 1
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpName)
		fmt.Fprintf(stderr, "错误: 关闭签名文件失败：%v\n", err)
		return 1
	}
	if err := os.Rename(tmpName, outPath); err != nil {
		_ = os.Remove(tmpName)
		fmt.Fprintf(stderr, "错误: 保存签名文件失败：%v\n", err)
		return 1
	}

	ids := make([]string, 0, len(privs))
	for _, k := range privs {
		ids = append(ids, k.ID)
	}
	fmt.Fprintf(stdout, "已生成发布签名：%s（版本 %s，密钥 %s）\n", outPath, versionTag, strings.Join(ids, ","))
	return 0
}
