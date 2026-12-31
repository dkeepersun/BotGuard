package rotate

import (
	"bytes"
	"encoding/base64"
	"github.com/dkeepersun/BotGuard/internal/service/imagegen"
	"image"
	"image/png"
	"math"
	"math/rand/v2"
	"os"
	"strings"
	"testing"
	"time"
)

func decodePNG(t *testing.T, url string) image.Image {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(url, "data:image/png;base64,"))
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	return img
}

// mismatch is the mean colour difference between the disc shown turned by
// turn degrees and the original picture under it, after matching per-channel
// mean and standard deviation (the disc intentionally applies per-channel gain,
// offset, and ±6 grain to defeat raw RGB L1 seam matching).
func mismatch(disc image.Image, full *image.RGBA, p Puzzle, turn float64) (raw, norm float64) {
	sin, cos := math.Sincos(-turn * math.Pi / 180)
	half := float64(disc.Bounds().Dx()) / 2
	var samples [][6]float64
	var sumD, sumO, sqD, sqO [3]float64
	for y := -p.Radius + 7; y < p.Radius-7; y += 2 {
		for x := -p.Radius + 7; x < p.Radius-7; x += 2 {
			if math.Hypot(float64(x), float64(y)) > float64(p.Radius)-7 {
				continue
			}
			// Screen point p shows disc(Rot(-turn)·p).
			qx, qy := float64(x)*cos-float64(y)*sin, float64(x)*sin+float64(y)*cos
			dr, dg, db, _ := disc.At(int(qx+half), int(qy+half)).RGBA()
			o := full.RGBAAt(p.CX+x, p.CY+y)
			dVals := [3]float64{float64(dr >> 8), float64(dg >> 8), float64(db >> 8)}
			oVals := [3]float64{float64(o.R), float64(o.G), float64(o.B)}
			samples = append(samples, [6]float64{dVals[0], dVals[1], dVals[2], oVals[0], oVals[1], oVals[2]})
			for c := range 3 {
				sumD[c] += dVals[c]
				sumO[c] += oVals[c]
				sqD[c] += dVals[c] * dVals[c]
				sqO[c] += oVals[c] * oVals[c]
			}
		}
	}
	n := float64(len(samples))
	var k, b [3]float64
	for c := range 3 {
		meanD, meanO := sumD[c]/n, sumO[c]/n
		sdD := math.Sqrt(math.Max(1e-6, sqD[c]/n-meanD*meanD))
		sdO := math.Sqrt(math.Max(1e-6, sqO[c]/n-meanO*meanO))
		k[c] = sdD / sdO
		b[c] = meanD - k[c]*meanO
	}
	for _, s := range samples {
		for c := range 3 {
			raw += math.Abs(s[c] - s[c+3])
			norm += math.Abs(s[c] - (k[c]*s[c+3] + b[c]))
		}
	}
	return raw / (n * 3), norm / (n * 3)
}

func TestTurningByTheAnswerRestoresThePicture(t *testing.T) {
	for seed := uint64(1); seed <= 20; seed++ {
		p, full, err := generate(rand.New(rand.NewPCG(seed, 7)), imagegen.Source{})
		if err != nil {
			t.Fatal(err)
		}
		if p.Angle < 30 || p.Angle > 330 {
			t.Fatalf("angle %f", p.Angle)
		}
		disc := decodePNG(t, p.Disc)
		rawRight, right := mismatch(disc, full, p, p.Angle)
		_, wrong := mismatch(disc, full, p, p.Angle+25)
		if right > 9.5 || wrong < right*2.5 {
			t.Errorf("seed %d: normalized right %.1f, 25° off %.1f", seed, right, wrong)
		}
		if rawRight < 2.5 || rawRight > 32 {
			t.Errorf("seed %d: expected subtle colour/grain shift on disc, got raw diff %.2f", seed, rawRight)
		}
	}
}

func TestBackgroundHidesTheDiscArea(t *testing.T) {
	p, _, err := generate(rand.New(rand.NewPCG(3, 3)), imagegen.Source{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(p.Background, "data:image/jpeg;base64,") || p.AnswerX() <= 0 || p.AnswerX() >= Track {
		t.Fatalf("%v %v", p.Background[:30], p.AnswerX())
	}
	if ToleranceX(7) != 5 {
		t.Fatal(ToleranceX(7))
	}
}

func TestGenerateIsFastEnough(t *testing.T) {
	r := rand.New(rand.NewPCG(9, 9))
	// The fastest of several batches: go test runs packages in parallel, and
	// a CI runner busy with them once failed a single 20-puzzle average.
	per := time.Duration(math.MaxInt64)
	for range 5 {
		start := time.Now()
		for i := 0; i < 4; i++ {
			if _, err := Generate(r, imagegen.Source{}); err != nil {
				t.Fatal(err)
			}
		}
		per = min(per, time.Since(start)/4)
	}
	t.Logf("%v per puzzle", per)
	if per > 40*time.Millisecond && !raceEnabled {
		t.Fatalf("too slow: %v", per)
	}
	if dir := os.Getenv("ROTATE_SAMPLE_DIR"); dir != "" {
		p, _ := Generate(r, imagegen.Source{})
		for name, url := range map[string]string{"bg.jpg": p.Background, "disc.png": p.Disc} {
			b, _ := base64.StdEncoding.DecodeString(url[strings.Index(url, ",")+1:])
			_ = os.WriteFile(dir+"/"+name, b, 0o644)
		}
	}
}
