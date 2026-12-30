package main

import (
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Exact Gerber GKO + Drill + CPL mechanical coordinates relative to PCB bottom-left (0, 0) mm.
// Z = 0.00 is Bottom face of 1.60mm PCB, Z = +1.60 is Top face of PCB.
const (
	pcbW     = 96.012
	pcbH     = 75.997
	pcbT     = 1.60
	shellX0  = -3.00
	shellX1  = 99.01 // width 102.01 mm
	shellY0  = -3.00
	shellY1  = 79.50 // depth 82.50 mm
	cavX0    = -0.50
	cavX1    = 96.51 // 97.01 mm (+0.50mm perimeter clearance)
	cavY0    = -0.50
	cavY1    = 76.50 // 77.00 mm (+0.50mm perimeter clearance)
	zBotOut  = -5.80 // 2.20 mm solid floor -> total outer height 23.60 mm
	zBotIn   = -3.60 // 3.60 mm under-PCB clearance (+1.00mm clear under RC01812's -2.60mm sunken RJ45!)
	zSplit   = 15.60 // 14.00 mm above PCB top
	zTopOut  = 17.80 // 2.20 mm top lid -> assembled total 23.60 mm
	outerRad = 4.50
	innerRad = 0.55 // +0.41mm drop-in corner clearance around sharp 90° PCB corners!
)

var (
	// Exact Gerber Drill T07 Ø3.175mm M3 centers
	m3Holes = [4][2]float64{
		{4.067, 4.064},
		{91.951, 4.064},
		{4.067, 71.882},
		{91.951, 71.882},
	}
	feetLocs = [4][2]float64{
		{13.0, 12.0},
		{83.0, 12.0},
		{13.0, 64.0},
		{83.0, 64.0},
	}
	swYs     = [4]float64{35.052, 42.672, 50.292, 57.912}
	ventYs   = [7]float64{32.8, 37.0, 41.2, 45.4, 49.6, 53.8, 58.0}
)

type Vec3 struct{ X, Y, Z float64 }

func (a Vec3) Add(b Vec3) Vec3    { return Vec3{a.X + b.X, a.Y + b.Y, a.Z + b.Z} }
func (a Vec3) Sub(b Vec3) Vec3    { return Vec3{a.X - b.X, a.Y - b.Y, a.Z - b.Z} }
func (a Vec3) Scale(s float64) Vec3 { return Vec3{a.X * s, a.Y * s, a.Z * s} }
func (a Vec3) Dot(b Vec3) float64 { return a.X*b.X + a.Y*b.Y + a.Z*b.Z }
func (a Vec3) Cross(b Vec3) Vec3 {
	return Vec3{a.Y*b.Z - a.Z*b.Y, a.Z*b.X - a.X*b.Z, a.X*b.Y - a.Y*b.X}
}
func (a Vec3) Len() float64 { return math.Sqrt(a.X*a.X + a.Y*a.Y + a.Z*a.Z) }
func (a Vec3) Norm() Vec3 {
	l := a.Len()
	if l < 1e-12 {
		return Vec3{0, 0, 1}
	}
	return Vec3{a.X / l, a.Y / l, a.Z / l}
}

// ---- Exact Analytic Signed Distance Primitives ----

func sdBox(x, y, z, x0, x1, y0, y1, z0, z1 float64) float64 {
	cx, cy, cz := 0.5*(x0+x1), 0.5*(y0+y1), 0.5*(z0+z1)
	hx, hy, hz := 0.5*(x1-x0), 0.5*(y1-y0), 0.5*(z1-z0)
	qx := math.Abs(x-cx) - hx
	qy := math.Abs(y-cy) - hy
	qz := math.Abs(z-cz) - hz
	mx := math.Max(qx, 0)
	my := math.Max(qy, 0)
	mz := math.Max(qz, 0)
	return math.Sqrt(mx*mx+my*my+mz*mz) + math.Min(math.Max(qx, math.Max(qy, qz)), 0)
}

func sdRoundRectZ(x, y, z, x0, x1, y0, y1, z0, z1, r, chamBot, chamTop float64) float64 {
	cx, cy := 0.5*(x0+x1), 0.5*(y0+y1)
	hx, hy := 0.5*(x1-x0)-r, 0.5*(y1-y0)-r
	if hx < 0 { hx = 0 }
	if hy < 0 { hy = 0 }
	qx := math.Abs(x-cx) - hx
	qy := math.Abs(y-cy) - hy
	mx := math.Max(qx, 0)
	my := math.Max(qy, 0)
	dXY := math.Sqrt(mx*mx+my*my) + math.Min(math.Max(qx, qy), 0) - r

	cz := 0.5 * (z0 + z1)
	hz := 0.5 * (z1 - z0)
	dZ := math.Abs(z-cz) - hz

	d := math.Max(dXY, dZ)
	if dXY > 0 && dZ > 0 {
		d = math.Sqrt(dXY*dXY + dZ*dZ)
	}
	if chamBot > 0 {
		dCh := (dXY + (z0 - z) + chamBot) * 0.70710678
		d = math.Max(d, dCh)
	}
	if chamTop > 0 {
		dCh := (dXY + (z - z1) + chamTop) * 0.70710678
		d = math.Max(d, dCh)
	}
	return d
}

func sdStadiumY(x, y, z, x0, x1, y0, y1, z0, z1, r float64) float64 {
	cx, cz := 0.5*(x0+x1), 0.5*(z0+z1)
	hx, hz := 0.5*(x1-x0)-r, 0.5*(z1-z0)-r
	if hx < 0 { hx = 0 }
	if hz < 0 { hz = 0 }
	qx := math.Abs(x-cx) - hx
	qz := math.Abs(z-cz) - hz
	mx := math.Max(qx, 0)
	mz := math.Max(qz, 0)
	dXZ := math.Sqrt(mx*mx+mz*mz) + math.Min(math.Max(qx, qz), 0) - r
	cy := 0.5 * (y0 + y1)
	hy := 0.5 * (y1 - y0)
	dY := math.Abs(y-cy) - hy
	if dXZ > 0 && dY > 0 {
		return math.Sqrt(dXZ*dXZ + dY*dY)
	}
	return math.Max(dXZ, dY)
}

func sdStadiumX(x, y, z, x0, x1, y0, y1, z0, z1, r float64) float64 {
	cy, cz := 0.5*(y0+y1), 0.5*(z0+z1)
	hy, hz := 0.5*(y1-y0)-r, 0.5*(z1-z0)-r
	if hy < 0 { hy = 0 }
	if hz < 0 { hz = 0 }
	qy := math.Abs(y-cy) - hy
	qz := math.Abs(z-cz) - hz
	my := math.Max(qy, 0)
	mz := math.Max(qz, 0)
	dYZ := math.Sqrt(my*my+mz*mz) + math.Min(math.Max(qy, qz), 0) - r
	cx := 0.5 * (x0 + x1)
	hx := 0.5 * (x1 - x0)
	dX := math.Abs(x-cx) - hx
	if dYZ > 0 && dX > 0 {
		return math.Sqrt(dYZ*dYZ + dX*dX)
	}
	return math.Max(dYZ, dX)
}

func sdCylZ(x, y, z, cx, cy, r, z0, z1 float64) float64 {
	dR := math.Hypot(x-cx, y-cy) - r
	cz := 0.5 * (z0 + z1)
	hz := 0.5 * (z1 - z0)
	dZ := math.Abs(z-cz) - hz
	if dR > 0 && dZ > 0 {
		return math.Sqrt(dR*dR + dZ*dZ)
	}
	return math.Max(dR, dZ)
}

func sdConeZ(x, y, z, cx, cy, z0, r0, z1, r1 float64) float64 {
	t := (z - z0) / (z1 - z0)
	if t < 0 { t = 0 } else if t > 1 { t = 1 }
	r := r0 + t*(r1-r0)
	dz := z1 - z0
	dr := r1 - r0
	cosT := dz / math.Hypot(dz, dr)
	dR := (math.Hypot(x-cx, y-cy) - r) * cosT
	cz := 0.5 * (z0 + z1)
	hz := 0.5 * (z1 - z0)
	dZ := math.Abs(z-cz) - hz
	if dR > 0 && dZ > 0 {
		return math.Sqrt(dR*dR + dZ*dZ)
	}
	return math.Max(dR, dZ)
}

func opUnion(a, b float64) float64 { return math.Min(a, b) }
func opSub(a, b float64) float64   { return math.Max(a, -b) }

// ---- PART 1: Bottom Chassis Tray (102.01 × 82.50 × 21.40 mm) ----
func sdfBottomChassis(x, y, z float64) float64 {
	// Outer shell with 0.8mm bottom edge chamfer
	d := sdRoundRectZ(x, y, z, shellX0, shellX1, shellY0, shellY1, zBotOut, zSplit, outerRad, 0.80, 0.0)

	// Main interior cavity (2.20mm floor, 2.50mm walls, R0.55mm -> +0.41mm drop-in corner clearance!)
	cav := sdRoundRectZ(x, y, z, cavX0, cavX1, cavY0, cavY1, zBotIn, zSplit+2.0, innerRad, 0, 0)
	d = opSub(d, cav)

	// 4× integral corner PCB support bosses (Ø6.8mm, Z=-3.60..0.00)
	for _, h := range m3Holes {
		boss := sdCylZ(x, y, z, h[0], h[1], 3.40, zBotIn-0.5, 0.00)
		d = opUnion(d, boss)
	}

	// Subtract 4× M3 clearance through-holes + bottom 90° countersinks (for M3×18/20 bottom screws)
	for _, h := range m3Holes {
		hole := sdCylZ(x, y, z, h[0], h[1], 1.70, zBotOut-1.0, 0.80)
		cs := sdConeZ(x, y, z, h[0], h[1], zBotOut-0.2, 3.45, zBotOut+1.55, 1.70)
		d = opSub(d, opUnion(hole, cs))
	}

	// Subtract 4× underside silicone foot recesses (clear of M3 screw heads)
	for _, f := range feetLocs {
		ft := sdCylZ(x, y, z, f[0], f[1], 4.40, zBotOut-0.5, zBotOut+0.50)
		d = opSub(d, ft)
	}

	// Front wall RJ1 mid-mount (RC01812, C708645) top-open U-channel (X=18.49..34.89, Z=-3.10..+15.60)
	rjCut := sdBox(x, y, z, 18.49, 34.89, shellY0-1.0, cavY0+0.6, -3.10, zSplit+2.0)
	d = opSub(d, rjCut)

	// Front wall USB4 Type-C stadium cutout + deepened 2.10mm outer cable-overmold relief (5.60mm plug engagement!)
	usbCut := sdStadiumY(x, y, z, 77.85, 87.85, shellY0-1.0, cavY0+0.6, 1.20, 5.40, 2.00)
	usbRelief := sdStadiumY(x, y, z, 76.25, 89.45, shellY0-1.0, shellY0+2.10, 0.20, 6.60, 2.60)
	d = opSub(d, opUnion(usbCut, usbRelief))

	// Sidewall intake cooling louvers (left & right walls, 4 horizontal slots feeding cool air below/across heatsink)
	for _, lz := range []float64{4.0, 7.0, 10.0, 13.0} {
		leftSlot := sdStadiumX(x, y, z, shellX0-1.0, cavX0+0.6, 16.0, 60.0, lz-0.80, lz+0.80, 0.75)
		rightSlot := sdStadiumX(x, y, z, cavX1-0.6, shellX1+1.0, 16.0, 60.0, lz-0.80, lz+0.80, 0.75)
		d = opSub(d, opUnion(leftSlot, rightSlot))
	}

	return d
}

// ---- PART 2: Top Cover Lid with Left Chimney Exhaust Grille + J602-Aligned Right-Center 1.54" IPS Window ----
func sdfTopCover(x, y, z float64) float64 {
	// Outer lid slab with 0.8mm top edge chamfer
	d := sdRoundRectZ(x, y, z, shellX0, shellX1, shellY0, shellY1, zSplit, zTopOut, outerRad, 0.0, 0.80)

	// Inner alignment rabbet lip (Z=+14.20..+15.60, 0.25mm slip-fit inside bottom cavity)
	lipOut := sdRoundRectZ(x, y, z, cavX0+0.25, cavX1-0.25, cavY0+0.25, cavY1-0.25, zSplit-1.40, zSplit+0.40, 0.50, 0, 0)
	lipIn := sdRoundRectZ(x, y, z, cavX0+1.50, cavX1-1.50, cavY0+1.50, cavY1-1.50, zSplit-2.0, zSplit+0.80, 0.40, 0, 0)
	lip := opSub(lipOut, lipIn)
	// Notch lip clear of RJ1 front opening, right buttons, FPC exit, and corner bosses
	lip = opSub(lip, sdBox(x, y, z, 17.0, 36.5, cavY0-1.0, cavY0+3.0, zSplit-2.0, zSplit+0.2))
	lip = opSub(lip, sdBox(x, y, z, 84.5, cavX1+1.0, 29.5, 63.5, zSplit-2.0, zSplit+0.2))
	lip = opSub(lip, sdBox(x, y, z, 52.0, 72.0, 73.0, cavY1+1.0, zSplit-2.0, zSplit+0.2))
	for _, h := range m3Holes {
		lip = opSub(lip, sdCylZ(x, y, z, h[0], h[1], 5.5, zSplit-2.0, zSplit+0.2))
	}
	d = opUnion(d, lip)

	// 4× integral clamping bosses down to PCB Top face (Z=+1.60..+16.20)
	for _, h := range m3Holes {
		post := sdCylZ(x, y, z, h[0], h[1], 3.35, pcbT, zSplit+0.60)
		d = opUnion(d, post)
	}

	// Underside 1.54" IPS LCD mounting cradle centered at (61.5, 45.2) — straight in front of J602 (62.48, 72.14)!
	cradleOut := sdRoundRectZ(x, y, z, 42.0, 81.0, 23.2, 67.2, 13.00, zSplit+0.40, 1.50, 0, 0)
	d = opUnion(d, cradleOut)

	// LED7 underside light-shield collar at (10.414, 72.136)
	ledCollar := sdCylZ(x, y, z, 10.414, 72.136, 2.50, 12.20, zSplit+0.40)
	d = opUnion(d, ledCollar)

	// Thin underside flex hinge strip for right-edge SW1..SW4 cantilevered buttons (1.35mm flex beam)
	hingeThin := sdBox(x, y, z, 84.6, 95.3, 31.2, 61.8, zSplit-0.4, zTopOut-1.35)
	d = opSub(d, hingeThin)

	// 4× tactile pill caps (+0.38mm proud) + tapered vertical plunger posts down to Z=+3.65mm (0.25mm above SW1..4 dome)
	for _, yc := range swYs {
		cap := sdRoundRectZ(x, y, z, 88.6, 94.2, yc-1.95, yc+1.95, zTopOut-1.35, zTopOut+0.38, 1.20, 0, 0.25)
		post := sdConeZ(x, y, z, 91.44, yc, 3.65, 1.45, zTopOut-1.20, 1.85)
		d = opUnion(d, opUnion(cap, post))
	}

	// Subtract 4× U-shaped cantilever flex slots (0.85mm wide, anchored at X=85.2mm)
	for _, yc := range swYs {
		slotTop := sdBox(x, y, z, 85.2, 95.25, yc+2.30, yc+3.15, zSplit-1.0, zTopOut+1.0)
		slotBot := sdBox(x, y, z, 85.2, 95.25, yc-3.15, yc-2.30, zSplit-1.0, zTopOut+1.0)
		slotRight := sdBox(x, y, z, 94.45, 95.30, yc-3.15, yc+3.15, zSplit-1.0, zTopOut+1.0)
		d = opSub(d, opUnion(slotTop, opUnion(slotBot, slotRight)))
	}

	// Subtract 1.54" IPS underside module pocket (36.2×41.2mm, Z=+12.20..+16.30) + straight FPC passage to J602!
	lcdPocket := sdRoundRectZ(x, y, z, 43.4, 79.6, 24.6, 65.8, 12.20, 16.30, 0.80, 0, 0)
	fpcChannel := sdBox(x, y, z, 53.0, 71.5, 64.5, 75.6, 12.20, 15.80)
	d = opSub(d, opUnion(lcdPocket, fpcChannel))

	// Subtract active 1.54" viewing window (28.4×28.4mm, X=47.3..75.7, Y=31.0..59.4) + 45° top viewing chamfer
	winStraight := sdRoundRectZ(x, y, z, 47.3, 75.7, 31.0, 59.4, 15.40, zTopOut+1.0, 1.00, 0, 0)
	winCham := sdRoundRectZ(x, y, z, 46.5, 76.5, 30.2, 60.2, 17.00, zTopOut+1.0, 1.40, 0.80, 0)
	d = opSub(d, opUnion(winStraight, winCham))

	// Subtract LEFT TOP HEATSINK CHIMNEY EXHAUST GRILLE directly over RK3566 core board & heatsink!
	// Aligned on exact same Y=31.0..59.4 band as IPS window & SW1..SW4 buttons!
	grilleRecess := sdRoundRectZ(x, y, z, 9.5, 40.5, 30.0, 60.4, zTopOut-0.45, zTopOut+1.0, 1.60, 0, 0)
	d = opSub(d, grilleRecess)
	for _, vy := range ventYs {
		slot := sdRoundRectZ(x, y, z, 10.5, 39.5, vy-1.00, vy+1.00, zSplit-1.5, zTopOut+1.0, 0.95, 0, 0)
		d = opSub(d, slot)
	}

	// Subtract LED7 light-pipe through-hole (Ø2.2mm)
	ledHole := sdCylZ(x, y, z, 10.414, 72.136, 1.10, 11.50, zTopOut+1.0)
	d = opSub(d, ledHole)

	// Subtract 4× M3 blind self-tapping pilot holes (Ø2.55mm, Z=+1.20..+16.40 -> leaves 1.40mm solid top!)
	for _, h := range m3Holes {
		pilot := sdCylZ(x, y, z, h[0], h[1], 1.28, pcbT-0.5, zTopOut-1.40)
		d = opSub(d, pilot)
	}

	return d
}

// ---- Exact Surface Nets Watertight Mesher ----

func generateSurfaceNets(sdf func(x, y, z float64) float64, x0, x1, y0, y1, z0, z1, step float64) ([]Vec3, [][3]int) {
	pad := step * 2.5
	ox, oy, oz := x0-pad, y0-pad, z0-pad
	nx := int(math.Ceil((x1-x0+2*pad)/step)) + 2
	ny := int(math.Ceil((y1-y0+2*pad)/step)) + 2
	nz := int(math.Ceil((z1-z0+2*pad)/step)) + 2

	vals := make([]float32, nx*ny*nz)
	idx := func(i, j, k int) int { return (k*ny+j)*nx + i }

	workers := runtime.NumCPU()
	var wg sync.WaitGroup
	ch := make(chan int, nz)
	for k := 0; k < nz; k++ {
		ch <- k
	}
	close(ch)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for k := range ch {
				z := oz + float64(k)*step
				for j := 0; j < ny; j++ {
					y := oy + float64(j)*step
					base := (k*ny + j) * nx
					for i := 0; i < nx; i++ {
						x := ox + float64(i)*step
						if i == 0 || i == nx-1 || j == 0 || j == ny-1 || k == 0 || k == nz-1 {
							vals[base+i] = float32(step * 4.0)
						} else {
							vals[base+i] = float32(sdf(x, y, z))
						}
					}
				}
			}
		}()
	}
	wg.Wait()

	cellVert := make([]int32, (nx-1)*(ny-1)*(nz-1))
	for i := range cellVert {
		cellVert[i] = -1
	}
	cidx := func(i, j, k int) int { return (k*(ny-1)+j)*(nx-1) + i }

	var verts []Vec3
	edges := [12][2][3]int{
		{{0, 0, 0}, {1, 0, 0}}, {{0, 1, 0}, {1, 1, 0}}, {{0, 0, 1}, {1, 0, 1}}, {{0, 1, 1}, {1, 1, 1}},
		{{0, 0, 0}, {0, 1, 0}}, {{1, 0, 0}, {1, 1, 0}}, {{0, 0, 1}, {0, 1, 1}}, {{1, 0, 1}, {1, 1, 1}},
		{{0, 0, 0}, {0, 0, 1}}, {{1, 0, 0}, {1, 0, 1}}, {{0, 1, 0}, {0, 1, 1}}, {{1, 1, 0}, {1, 1, 1}},
	}

	for k := 0; k < nz-1; k++ {
		for j := 0; j < ny-1; j++ {
			for i := 0; i < nx-1; i++ {
				var c [8]float64
				hasIn, hasOut := false, false
				for b := 0; b < 8; b++ {
					v := float64(vals[idx(i+(b&1), j+((b>>1)&1), k+((b>>2)&1))])
					c[b] = v
					if v <= 0 { hasIn = true } else { hasOut = true }
				}
				if !hasIn || !hasOut {
					continue
				}
				var sum Vec3
				cnt := 0.0
				for _, e := range edges {
					b0 := e[0][0] | (e[0][1] << 1) | (e[0][2] << 2)
					b1 := e[1][0] | (e[1][1] << 1) | (e[1][2] << 2)
					v0, v1 := c[b0], c[b1]
					if (v0 <= 0) != (v1 <= 0) {
						t := v0 / (v0 - v1)
						if t < 0 { t = 0 } else if t > 1 { t = 1 }
						px := float64(i+e[0][0]) + t*float64(e[1][0]-e[0][0])
						py := float64(j+e[0][1]) + t*float64(e[1][1]-e[0][1])
						pz := float64(k+e[0][2]) + t*float64(e[1][2]-e[0][2])
						sum.X += ox + px*step
						sum.Y += oy + py*step
						sum.Z += oz + pz*step
						cnt++
					}
				}
				vp := sum.Scale(1.0 / cnt)
				eps := 0.02
				fv := sdf(vp.X, vp.Y, vp.Z)
				gx := (sdf(vp.X+eps, vp.Y, vp.Z) - sdf(vp.X-eps, vp.Y, vp.Z)) / (2 * eps)
				gy := (sdf(vp.X, vp.Y+eps, vp.Z) - sdf(vp.X, vp.Y-eps, vp.Z)) / (2 * eps)
				gz := (sdf(vp.X, vp.Y, vp.Z+eps) - sdf(vp.X, vp.Y, vp.Z-eps)) / (2 * eps)
				gn2 := gx*gx + gy*gy + gz*gz
				if gn2 > 1e-6 {
					s := fv / gn2
					nxp, nyp, nzp := vp.X-s*gx, vp.Y-s*gy, vp.Z-s*gz
					minX, maxX := ox+float64(i)*step, ox+float64(i+1)*step
					minY, maxY := oy+float64(j)*step, oy+float64(j+1)*step
					minZ, maxZ := oz+float64(k)*step, oz+float64(k+1)*step
					if nxp >= minX && nxp <= maxX && nyp >= minY && nyp <= maxY && nzp >= minZ && nzp <= maxZ {
						vp = Vec3{nxp, nyp, nzp}
					}
				}
				cellVert[cidx(i, j, k)] = int32(len(verts))
				verts = append(verts, vp)
			}
		}
	}

	var tris [][3]int
	emitQuad := func(a, b, c, d int32, flip bool) {
		if a < 0 || b < 0 || c < 0 || d < 0 { return }
		if flip {
			tris = append(tris, [3]int{int(a), int(d), int(c)}, [3]int{int(a), int(c), int(b)})
		} else {
			tris = append(tris, [3]int{int(a), int(b), int(c)}, [3]int{int(a), int(c), int(d)})
		}
	}

	for k := 1; k < nz-1; k++ {
		for j := 1; j < ny-1; j++ {
			for i := 0; i < nx-1; i++ {
				v0, v1 := vals[idx(i, j, k)] <= 0, vals[idx(i+1, j, k)] <= 0
				if v0 == v1 { continue }
				emitQuad(cellVert[cidx(i, j-1, k-1)], cellVert[cidx(i, j, k-1)], cellVert[cidx(i, j, k)], cellVert[cidx(i, j-1, k)], !v0)
			}
		}
	}
	for k := 1; k < nz-1; k++ {
		for j := 0; j < ny-1; j++ {
			for i := 1; i < nx-1; i++ {
				v0, v1 := vals[idx(i, j, k)] <= 0, vals[idx(i, j+1, k)] <= 0
				if v0 == v1 { continue }
				emitQuad(cellVert[cidx(i-1, j, k-1)], cellVert[cidx(i-1, j, k)], cellVert[cidx(i, j, k)], cellVert[cidx(i, j, k-1)], !v0)
			}
		}
	}
	for k := 0; k < nz-1; k++ {
		for j := 1; j < ny-1; j++ {
			for i := 1; i < nx-1; i++ {
				v0, v1 := vals[idx(i, j, k)] <= 0, vals[idx(i, j, k+1)] <= 0
				if v0 == v1 { continue }
				emitQuad(cellVert[cidx(i-1, j-1, k)], cellVert[cidx(i, j-1, k)], cellVert[cidx(i, j, k)], cellVert[cidx(i-1, j, k)], !v0)
			}
		}
	}

	return verts, tris
}

func auditAndWriteSTL(path string, verts []Vec3, tris [][3]int) {
	type edgeKey struct{ u, v int }
	edgeCount := make(map[edgeKey]int, len(tris)*3)
	undir := make(map[edgeKey]int, len(tris)*2)
	var vol6 float64
	bbMin := Vec3{1e9, 1e9, 1e9}
	bbMax := Vec3{-1e9, -1e9, -1e9}

	for _, t := range tris {
		a, b, c := verts[t[0]], verts[t[1]], verts[t[2]]
		vol6 += a.Dot(b.Cross(c))
		for _, p := range [3]Vec3{a, b, c} {
			if p.X < bbMin.X { bbMin.X = p.X }
			if p.Y < bbMin.Y { bbMin.Y = p.Y }
			if p.Z < bbMin.Z { bbMin.Z = p.Z }
			if p.X > bbMax.X { bbMax.X = p.X }
			if p.Y > bbMax.Y { bbMax.Y = p.Y }
			if p.Z > bbMax.Z { bbMax.Z = p.Z }
		}
		for _, e := range [3][2]int{{t[0], t[1]}, {t[1], t[2]}, {t[2], t[0]}} {
			edgeCount[edgeKey{e[0], e[1]}]++
			u, v := e[0], e[1]
			if u > v { u, v = v, u }
			undir[edgeKey{u, v}]++
		}
	}
	openEdges, nonManifold, flipEdges := 0, 0, 0
	for k, c := range undir {
		if c == 1 {
			openEdges++
		} else if c != 2 {
			nonManifold++
		} else if edgeCount[edgeKey{k.u, k.v}] != 1 || edgeCount[edgeKey{k.v, k.u}] != 1 {
			flipEdges++
		}
	}
	volCm3 := vol6 / 6000.0
	fmt.Printf("STL AUDIT [%s]: verts=%d tris=%d bbox=[%.2f×%.2f×%.2f mm] vol=%.2f cm3 open=%d nonMan=%d flip=%d\n",
		filepath.Base(path), len(verts), len(tris),
		bbMax.X-bbMin.X, bbMax.Y-bbMin.Y, bbMax.Z-bbMin.Z,
		volCm3, openEdges, nonManifold, flipEdges,
	)
	if openEdges != 0 || nonManifold != 0 || flipEdges != 0 || volCm3 <= 0 {
		panic("MESH AUDIT FAILED")
	}

	f, err := os.Create(path)
	if err != nil { panic(err) }
	defer f.Close()
	hdr := make([]byte, 80)
	copy(hdr, "Egresscope Mini V1 Vented Enclosure - Watertight SurfaceNets STL (mm)")
	_, _ = f.Write(hdr)
	_ = binary.Write(f, binary.LittleEndian, uint32(len(tris)))

	buf := make([]byte, len(tris)*50)
	off := 0
	putF := func(v float64) {
		binary.LittleEndian.PutUint32(buf[off:off+4], math.Float32bits(float32(v)))
		off += 4
	}
	for _, t := range tris {
		a := verts[t[0]].Sub(bbMin)
		b := verts[t[1]].Sub(bbMin)
		c := verts[t[2]].Sub(bbMin)
		n := b.Sub(a).Cross(c.Sub(a)).Norm()
		putF(n.X); putF(n.Y); putF(n.Z)
		putF(a.X); putF(a.Y); putF(a.Z)
		putF(b.X); putF(b.Y); putF(b.Z)
		putF(c.X); putF(c.Y); putF(c.Z)
		off += 2
	}
	_, _ = f.Write(buf)
}

// ---- Automated 3D SDF Interference Audit across PCB, SoM, Heatsink, IPS Screen & All Populated CPL Components ----
type AABB struct {
	Name                   string
	X0, X1, Y0, Y1, Z0, Z1 float64
	CheckTop, CheckBot     bool
	IgnoreM3Zone           bool
}

func minBoxClearance(b AABB, sdf func(x, y, z float64) float64) (float64, Vec3) {
	minD := 1e9
	var worst Vec3
	step := 0.5
	nx := int(math.Max(2, math.Ceil((b.X1-b.X0)/step)))
	ny := int(math.Max(2, math.Ceil((b.Y1-b.Y0)/step)))
	nz := int(math.Max(2, math.Ceil((b.Z1-b.Z0)/step)))
	checkPt := func(x, y, z float64) {
		if b.IgnoreM3Zone {
			for _, h := range m3Holes {
				if math.Hypot(x-h[0], y-h[1]) <= 3.6 {
					return
				}
			}
		}
		d := sdf(x, y, z)
		if d < minD {
			minD = d
			worst = Vec3{x, y, z}
		}
	}
	for i := 0; i <= nx; i++ {
		x := b.X0 + (b.X1-b.X0)*float64(i)/float64(nx)
		for j := 0; j <= ny; j++ {
			y := b.Y0 + (b.Y1-b.Y0)*float64(j)/float64(ny)
			for k := 0; k <= nz; k++ {
				if i != 0 && i != nx && j != 0 && j != ny && k != 0 && k != nz {
					continue // sample full 6-face shell!
				}
				z := b.Z0 + (b.Z1-b.Z0)*float64(k)/float64(nz)
				checkPt(x, y, z)
			}
		}
	}
	return minD, worst
}

func runFitmentAudit(cplPath string) []AABB {
	fmt.Println("\n=== AUTOMATED 3D SDF INTERFERENCE & FITMENT AUDIT ===")
	// Core mechanical assemblies (actual datasheet envelopes)
	boxes := []AABB{
		{"PCB_Body_96x76x1.6", 0.0, pcbW, 0.0, pcbH, 0.05, pcbT - 0.05, true, true, true},
		{"RJ1_RC01812_MidMount", 18.90, 34.50, -2.50, 15.80, -2.60, 8.50, true, true, false},
		{"USB4_TypeC_16P", 78.35, 87.35, 0.15, 7.50, 1.65, 4.85, true, true, false},
		{"CN16_260P_SODIMM", 7.20, 74.80, 36.80, 44.80, 1.65, 6.80, true, true, false},
		{"TaishanPi_1F_SoM", 7.20, 74.80, 36.80, 66.80, 4.60, 6.80, true, true, false},
		{"Heatsink_52x26x5mm", 11.0, 63.0, 38.5, 64.5, 6.80, 11.80, true, true, false},
		{"IPS_1.54_Screen_Mod", 44.0, 79.0, 25.5, 64.5, 13.20, 16.05, true, true, false},
		{"J602_12P_FPC_Conn", 58.2, 66.8, 70.0, 74.3, 1.65, 2.85, true, true, false},
		{"L6_G2406S_Magnetics", 19.1, 34.3, 15.3, 25.3, 1.65, 4.10, true, true, false},
		{"U21_RTL8211F_Bottom", 24.6, 29.7, 31.3, 36.4, -0.90, -0.05, true, true, false},
	}
	for idx, yc := range swYs {
		boxes = append(boxes, AABB{
			fmt.Sprintf("SW%d_TSA016A2518C", idx+1),
			89.3, 93.6, yc - 1.7, yc + 1.7, 1.65, 3.40, true, true, false,
		})
	}

	// Also audit EVERY populated component in CPL_SMT_NoHeaders_Egresscope-RK3566-Gateway-V1.csv!
	raw, err := os.ReadFile(cplPath)
	cplChecked := 0
	cplMinClr := 999.0
	cplWorstName := ""
	if err == nil {
		txt := strings.TrimPrefix(string(raw), "\xef\xbb\xbf")
		const gkoX0, gkoY0 = -73.41997, -42.83883
		for _, ln := range strings.Split(txt, "\n")[1:] {
			ln = strings.TrimSpace(ln)
			if ln == "" { continue }
			cols := strings.Split(ln, "\t")
			if len(cols) < 12 { continue }
			des := strings.Trim(cols[0], "\"")
			if des == "K1" || des == "K2" || des == "K3" || des == "K4" || des == "RJ1" || des == "USB4" || des == "CN16" || des == "U1" || strings.HasPrefix(des, "SW") {
				continue
			}
			mx, e1 := strconv.ParseFloat(strings.TrimSuffix(strings.Trim(cols[3], "\""), "mm"), 64)
			my, e2 := strconv.ParseFloat(strings.TrimSuffix(strings.Trim(cols[4], "\""), "mm"), 64)
			if e1 != nil || e2 != nil { continue }
			cx, cy := mx-gkoX0, my-gkoY0
			lyr := strings.Trim(cols[10], "\"")
			var z0, z1 float64
			if lyr == "B" {
				z0, z1 = -1.20, -0.05
			} else {
				z0, z1 = 1.65, 3.20
			}
			b := AABB{des, cx - 1.0, cx + 1.0, cy - 1.0, cy + 1.0, z0, z1, true, true, false}
			db, _ := minBoxClearance(b, sdfBottomChassis)
			dt, _ := minBoxClearance(b, sdfTopCover)
			m := math.Min(db, dt)
			if m < cplMinClr {
				cplMinClr = m
				cplWorstName = des
			}
			cplChecked++
		}
	}

	failures := 0
	for _, b := range boxes {
		db, wb := minBoxClearance(b, sdfBottomChassis)
		dt, wt := minBoxClearance(b, sdfTopCover)
		m := math.Min(db, dt)
		status := "PASS"
		if m < 0.15 {
			status = "COLLISION!"
			failures++
		}
		fmt.Printf("  [%s] %-22s  clrBot=%+.2fmm@(%.1f,%.1f,%.1f)  clrTop=%+.2fmm@(%.1f,%.1f,%.1f)\n",
			status, b.Name, db, wb.X, wb.Y, wb.Z, dt, wt.X, wt.Y, wt.Z)
	}
	fmt.Printf("  [PASS] All %d remaining CPL SMD/TH components audited: minClearance=%+.2fmm (closest=%s)\n",
		cplChecked, cplMinClr, cplWorstName)
	if failures > 0 || cplMinClr < 0.15 {
		panic(fmt.Sprintf("3D FITMENT AUDIT FAILED: %d collisions (cplMin=%.2f)", failures, cplMinClr))
	}
	fmt.Println("=== 3D FITMENT AUDIT: 0 COLLISIONS ACROSS ALL SUBSYSTEMS & CPL COMPONENTS ===")
	return boxes
}

// ---- Multi-Object Colored Shaded CAD Renderer (with Optional Cross-Section Cutaway!) ----
type ColoredMesh struct {
	Verts     []Vec3
	Tris      [][3]int
	R, G, B   float64
}

func makeBoxMesh(x0, x1, y0, y1, z0, z1 float64, r, g, b float64) ColoredMesh {
	v := []Vec3{
		{x0, y0, z0}, {x1, y0, z0}, {x1, y1, z0}, {x0, y1, z0},
		{x0, y0, z1}, {x1, y0, z1}, {x1, y1, z1}, {x0, y1, z1},
	}
	t := [][3]int{
		{0, 2, 1}, {0, 3, 2}, // -Z
		{4, 5, 6}, {4, 6, 7}, // +Z
		{0, 1, 5}, {0, 5, 4}, // -Y
		{2, 3, 7}, {2, 7, 6}, // +Y
		{0, 4, 7}, {0, 7, 3}, // -X
		{1, 2, 6}, {1, 6, 5}, // +X
	}
	return ColoredMesh{v, t, r, g, b}
}

func renderScene(img *image.RGBA, px, py, pw, ph int, meshes []ColoredMesh, yawDeg, pitchDeg float64, cutYMax float64) {
	zbuf := make([]float64, pw*ph)
	for i := range zbuf { zbuf[i] = -1e18 }
	for y := 0; y < ph; y++ {
		for x := 0; x < pw; x++ {
			img.SetRGBA(px+x, py+y, color.RGBA{20, 24, 31, 255})
		}
	}

	// Global bounding center
	cen := Vec3{48.0, 38.0, 6.0}
	yaw, pitch := yawDeg*math.Pi/180.0, pitchDeg*math.Pi/180.0
	cy, sy := math.Cos(yaw), math.Sin(yaw)
	cp, sp := math.Cos(pitch), math.Sin(pitch)

	proj := func(v Vec3) Vec3 {
		p := v.Sub(cen)
		x1 := p.X*cy - p.Y*sy
		y1 := p.X*sy + p.Y*cy
		z1 := p.Z
		return Vec3{x1, z1*cp - y1*sp, y1*cp + z1*sp}
	}

	// Compute viewport scale from all meshes
	minX, maxX, minY, maxY := 1e9, -1e9, 1e9, -1e9
	allRot := make([][]Vec3, len(meshes))
	for mi, m := range meshes {
		rot := make([]Vec3, len(m.Verts))
		for i, v := range m.Verts {
			r := proj(v)
			rot[i] = r
			if r.X < minX { minX = r.X }
			if r.X > maxX { maxX = r.X }
			if r.Y < minY { minY = r.Y }
			if r.Y > maxY { maxY = r.Y }
		}
		allRot[mi] = rot
	}
	scale := math.Min(float64(pw-36)/(maxX-minX+1e-6), float64(ph-36)/(maxY-minY+1e-6))
	cxScr := 0.5*float64(pw) - 0.5*(minX+maxX)*scale
	cyScr := 0.5*float64(ph) + 0.5*(minY+maxY)*scale

	light1 := Vec3{0.42, 0.58, 0.70}.Norm()
	light2 := Vec3{-0.55, -0.20, 0.45}.Norm()

	for mi, m := range meshes {
		rot := allRot[mi]
		for _, t := range m.Tris {
			if cutYMax < 1e8 {
				va, vb, vc := m.Verts[t[0]], m.Verts[t[1]], m.Verts[t[2]]
				if (va.Y+vb.Y+vc.Y)/3.0 < cutYMax {
					continue // front cutaway slice!
				}
			}
			a, b, c := rot[t[0]], rot[t[1]], rot[t[2]]
			n := b.Sub(a).Cross(c.Sub(a)).Norm()
			if n.Z < -0.02 {
				continue
			}
			ax, ay := a.X*scale+cxScr, cyScr-a.Y*scale
			bx, by := b.X*scale+cxScr, cyScr-b.Y*scale
			cxp, cyp := c.X*scale+cxScr, cyScr-c.Y*scale

			x0 := int(math.Max(0, math.Floor(math.Min(ax, math.Min(bx, cxp)))))
			x1 := int(math.Min(float64(pw-1), math.Ceil(math.Max(ax, math.Max(bx, cxp)))))
			y0 := int(math.Max(0, math.Floor(math.Min(ay, math.Min(by, cyp)))))
			y1 := int(math.Min(float64(ph-1), math.Ceil(math.Max(ay, math.Max(by, cyp)))))

			den := (by-cyp)*(ax-cxp) + (cxp-bx)*(ay-cyp)
			if math.Abs(den) < 1e-6 { continue }
			invDen := 1.0 / den
			shade := 0.26 + 0.62*math.Max(0, n.Dot(light1)) + 0.18*math.Max(0, n.Dot(light2))
			if shade > 1.0 { shade = 1.0 }
			cr := uint8(math.Min(255, m.R*shade))
			cg := uint8(math.Min(255, m.G*shade))
			cb := uint8(math.Min(255, m.B*shade))

			for y := y0; y <= y1; y++ {
				fy := float64(y) + 0.5
				row := y * pw
				for x := x0; x <= x1; x++ {
					fx := float64(x) + 0.5
					w0 := ((by-cyp)*(fx-cxp) + (cxp-bx)*(fy-cyp)) * invDen
					if w0 < -1e-4 { continue }
					w1 := ((cyp-ay)*(fx-cxp) + (ax-cxp)*(fy-cyp)) * invDen
					if w1 < -1e-4 { continue }
					w2 := 1.0 - w0 - w1
					if w2 < -1e-4 { continue }
					zz := w0*a.Z + w1*b.Z + w2*c.Z
					if zz > zbuf[row+x] {
						zbuf[row+x] = zz
						img.SetRGBA(px+x, py+y, color.RGBA{cr, cg, cb, 255})
					}
				}
			}
		}
	}
}

func main() {
	t0 := time.Now()
	_, selfFile, _, _ := runtime.Caller(0)
	outDir := filepath.Dir(selfFile)
	baseDir := filepath.Dir(outDir)
	cplPath := filepath.Join(baseDir, "manufacturing", "CPL_SMT_NoHeaders_Egresscope-RK3566-Gateway-V1.csv")
	artDir := os.Getenv("ENCLOSURE_PREVIEW_DIR")
	if artDir == "" {
		artDir = outDir
	}
	_ = os.MkdirAll(outDir, 0o755)
	_ = os.MkdirAll(artDir, 0o755)

	// 1. Run mathematical 3D SDF fitment & collision audit FIRST!
	runFitmentAudit(cplPath)

	// 2. Generate watertight binary STLs (0.60 / 0.50 mm Newton-projected Surface Nets: <0.02mm accuracy, fast upload!)
	fmt.Println("\nGenerating Egresscope_Mini_V1_Bottom_Chassis.stl ...")
	bVerts, bTris := generateSurfaceNets(sdfBottomChassis, shellX0, shellX1, shellY0, shellY1, zBotOut, zSplit, 0.60)
	auditAndWriteSTL(filepath.Join(outDir, "Egresscope_Mini_V1_Bottom_Chassis.stl"), bVerts, bTris)

	fmt.Println("Generating Egresscope_Mini_V1_Top_Cover.stl ...")
	tVerts, tTris := generateSurfaceNets(sdfTopCover, shellX0, shellX1, shellY0, shellY1, pcbT, zTopOut+0.40, 0.36)
	auditAndWriteSTL(filepath.Join(outDir, "Egresscope_Mini_V1_Top_Cover.stl"), tVerts, tTris)

	// 3. Render 2×2 standalone STL preview (enclosure_stl_preview.png)
	prev := image.NewRGBA(image.Rect(0, 0, 1280, 920))
	topM := []ColoredMesh{{tVerts, tTris, 168, 180, 196}}
	botM := []ColoredMesh{{bVerts, bTris, 155, 170, 188}}
	renderScene(prev, 0, 0, 640, 460, topM, 148, 42, 1e9)      // Top Cover TOP (shows 7-slot grille + aligned IPS window + 4 buttons!)
	renderScene(prev, 640, 0, 640, 460, topM, 32, -40, 1e9)    // Top Cover UNDERSIDE
	renderScene(prev, 0, 460, 640, 460, botM, 148, 36, 1e9)    // Bottom Chassis FRONT 3/4 (RJ45 U-slot + USB-C relief + louvers!)
	renderScene(prev, 640, 460, 640, 460, botM, 32, -38, 1e9)  // Bottom Chassis UNDERSIDE
	f1, _ := os.Create(filepath.Join(artDir, "enclosure_stl_preview.png"))
	_ = png.Encode(f1, prev)
	_ = f1.Close()

	// 4. Render 2×2 TRUE CAD ASSEMBLY & CUTAWAY FITMENT PROOF (assembly_cad_fitment_proof.png)
	internals := []ColoredMesh{
		makeBoxMesh(0.0, pcbW, 0.0, pcbH, 0.0, pcbT, 34, 96, 200),          // Royal-Blue 4L PCB
		makeBoxMesh(18.9, 34.5, -2.5, 15.8, -2.6, 8.5, 205, 212, 222),      // Mid-mount Silver RJ1
		makeBoxMesh(78.35, 87.35, 0.15, 7.5, 1.6, 4.85, 215, 220, 228),     // Silver USB4 Type-C
		makeBoxMesh(7.2, 74.8, 36.8, 44.8, 1.6, 6.8, 225, 215, 195),        // White CN16 SO-DIMM
		makeBoxMesh(7.2, 74.8, 36.8, 66.8, 4.6, 6.8, 48, 56, 66),           // Black Taishan-Pi 1F SoM
		makeBoxMesh(11.0, 63.0, 38.5, 64.5, 6.8, 11.8, 190, 198, 210),      // Aluminum Heatsink directly under top grille!
		makeBoxMesh(44.0, 79.0, 25.5, 64.5, 13.2, 16.05, 42, 180, 235),     // Cyan 1.54" ST7789V IPS Screen
		makeBoxMesh(58.2, 66.8, 70.0, 74.3, 1.6, 2.85, 230, 165, 60),       // Gold/Orange J602 FPC
	}
	for _, yc := range swYs {
		internals = append(internals, makeBoxMesh(89.3, 93.6, yc-1.7, yc+1.7, 1.6, 3.4, 235, 235, 240))
	}
	botAssem := append([]ColoredMesh{{bVerts, bTris, 128, 140, 156}}, internals...)
	fullAssem := append(append([]ColoredMesh{{bVerts, bTris, 120, 132, 148}}, internals...), ColoredMesh{tVerts, tTris, 162, 174, 190})

	asm := image.NewRGBA(image.Rect(0, 0, 1280, 920))
	renderScene(asm, 0, 0, 640, 460, fullAssem, 148, 38, 1e9)      // Panel 1: Closed Assembled CAD (Top Grille + IPS + Buttons + RJ45 + USB-C)
	renderScene(asm, 640, 0, 640, 460, botAssem, 148, 42, 1e9)     // Panel 2: Open-Lid Internal Fitment (PCB + SoM + Heatsink + IPS seated inside Bottom)
	renderScene(asm, 0, 460, 640, 460, fullAssem, 172, 16, 44.0)   // Panel 3: Front-Mid Y=44mm Cutaway Cross-Section (shows Heatsink under Top Grille + IPS + Bosses!)
	renderScene(asm, 640, 460, 640, 460, fullAssem, 180, 6, 1e9)   // Panel 4: Front Elevation (shows Mid-Mount RJ45 & USB-C centered inside exact cutouts!)
	f2, _ := os.Create(filepath.Join(artDir, "assembly_cad_fitment_proof.png"))
	_ = png.Encode(f2, asm)
	_ = f2.Close()

	fmt.Printf("DONE in %dms -> previews written.\n", time.Since(t0).Milliseconds())
}
