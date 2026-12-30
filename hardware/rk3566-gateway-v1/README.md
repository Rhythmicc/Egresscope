# Egresscope-RK3566-Gateway-V1 Carrier Board & Appliance Kit

Dedicated **4-layer Gigabit transparent gateway carrier board** (`96.0 × 76.0 mm`, JLCPCB `100 × 100 mm` tier) for the **LCSC Taishan-Pi 1F RK3566 (260-Pin DDR4 SO-DIMM, 2 GB RAM + 16 GB eMMC)** compute module, paired with the zero-Python single-binary `egresscope-gateway` (`~49 MiB` live RAM) and onboard `ST7789V` SPI IPS display HUD.

## Hardware Specifications

| Subsystem | Implementation | Notes |
| --- | --- | --- |
| **Compute SoM** | LCSC Taishan-Pi 1F RK3566 (`CN16` FOXCONN `AS0A826-H2SB-7H` + `U1` M2.5 SMT standoff) | 2 GB LPDDR4 + 16 GB eMMC (`>20×` RAM headroom over `49 MiB` Go binary) |
| **PCB Stackup** | 4-Layer `1.6 mm` FR-4 (`Top / PWR02 / GND03 / Bottom`), `96.01 × 76.00 mm`, ENIG / HASL | JLCPCB `JLC04161H-7628`, 4 symmetric M3 corner holes (`87.88 × 67.82 mm`) |
| **Gigabit Ethernet** | `U21` `RTL8211F-CG` (1.8 V RGMII) + `X2` 25 MHz + `L6` `G2406S` + `RJ1` `RC01812` | Preserves official factory length-matched RGMII + MDI layout intact |
| **Primary Power (V1)** | `USB4` 16P Type-C 5 V + OTG flashing (`F501` 4A PTC + `TVS501` `SMBJ5.0CA` + `D501` `SS54`) | `U501` `SY8089AAAC` + `L501` `2.2 µH` (`R503` 453 kΩ / `R504` 100 kΩ → `3.32 V / 2 A`) |
| **PoE 802.3af (DNP)** | `DB501/502` `MB10S` + `U502` 10P 2.54 mm SIP (`Ag9705`/`DP9705` compatible) + `D502` `SS54` + `C506` | `AddIntoBom=false`, `AddIntoPcb=true`; IEEE 802.3af Mode A (`MCT1/MCT4`) & Mode B (`MCT3/MCT2`) with HV copper keepout |
| **Onboard IPS Display** | `J601` 1×8P 2.54 mm header + `J602` 12P 0.5 mm FPC (`ST7789V` 1.54" 240×240 / 1.9" 170×320) | `SPI3_M1` (40 MHz) + `PWM0_M0` dual backlight (`R604` active-high for 8P module + `Q601` `AO3400A` sink for 12P FPC) |
| **Controls & Debug** | `SW1` PWR, `SW2` REC/MaskROM, `SW3` RST, `SW4` USER (`GPIO3_C7`), `LED7` RGB, `H1` UART2 (`1.5 Mbps`) | Side-accessible buttons; `SW4` toggles HUD pages (`Gateway IP` / `Diagnostics`) |

## Pinout Cross-Reference (PCB ↔ Linux Device Tree)

| Signal | RK3566 Pin | PCB Net | Function |
| --- | --- | --- | --- |
| SPI3 Clock | `GPIO4_C2` | `SPI3_CLK_M1` | `J601.3` / `J602.9` `SCL` |
| SPI3 MOSI | `GPIO4_C3` | `SPI3_MOSI_M1` | `J601.4` / `J602.8` `SDA` |
| Display Reset | `GPIO3_C1` | `GPIO3_C1` | `J601.5` / `J602.6` `RES` (active low) |
| Display D/C | `GPIO3_B6` | `GPIO3_B6` | `J601.6` / `J602.7` `DC` |
| Display CS | `GPIO3_B5` | `GPIO3_B5` | `J601.7` / `J602.11` `CS` (active low) |
| Backlight PWM | `GPIO0_C7` | `PWM0_M0` | `20 kHz` PWM → `R604` → `J601.8` & `Q601` → `J602.3` |
| Status RGB LED | `GPIO1_B0/B1/B2` | `GPIO1_B0..B2` | `LED7` Red (fault) / Green (online) / Blue (Tailscale mesh) |
| User Key (`SW4`) | `GPIO3_C7` | `GPIO3_C7` | Linux `KEY_PROG1` → switches `hwdisplay` HUD page |

## Fabrication & SMT Ordering (JLCPCB)

All production artifacts live under [`manufacturing/`](manufacturing/) and [`project/`](project/):

1. Upload `manufacturing/Gerber_Egresscope-RK3566-Gateway-V1.zip` to JLCPCB:
   - Layers: **4**, Dimensions: **96.0 × 76.0 mm**, Thickness: **1.6 mm**, Stackup: **`JLC04161H-7628`** (impedance controlled optional for RGMII/USB), Surface finish: **ENIG** (recommended for 0.5 mm SO-DIMM `CN16` & 0.4 mm WQFN `U21`).
2. Enable SMT Assembly (Top & Bottom) and upload:
   - `manufacturing/BOM_Egresscope-RK3566-Gateway-V1.csv` (PoE DNP parts `DB501, DB502, U502, D502, C506` are automatically excluded from SMT BOM).
   - `manufacturing/CPL_Egresscope-RK3566-Gateway-V1.csv` (verify `CN16`, `U21`, `U501`, `D501`, `Q601` orientation in JLCPCB 3D placement preview).
3. **Optional Later PoE Upgrade**: To populate the reserved 802.3af PoE PD section without re-spinning the PCB, replace `L6` (`G2406S`) with a 350 mA DC-bias Gigabit PoE magnetics transformer (e.g. `H5007NL` / `G24103SKG`), populate `U502` (`Ag9705`/`DP9705` 5 V 10P SIP — or external `DB501/DB502` `MB10S` bridges for DC-input modules), `C506` (`22 µF`), and `D502` (`SS54`).

## Flashing & Appliance Setup (Egresscope OS on Taishan-Pi 1F)

1. Flash a minimal Armbian / Debian Bookworm image to the Taishan-Pi 1F eMMC via `USB4` (hold `SW2` `REC` while plugging Type-C into host, flash with `rkdeveloptool`).
2. Build the static ARM64 pure-Go gateway binary (zero Python runtime, built-in `hwdisplay` ST7789V HUD):
   ```bash
   cd clients/core
   CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -tags with_gvisor -trimpath -ldflags="-s -w" -o egresscope-gateway ./cmd/egresscope-gateway
   ```
3. Copy `egresscope-gateway`, built Web UI (`clients/docker/dist`), and `hardware/rk3566-gateway-v1/` onto the board and run:
   ```bash
   sudo bash hardware/rk3566-gateway-v1/os/install-appliance.sh
   sudo systemctl enable --now egresscope-gateway
   sudo reboot
   ```
4. Once booted, the onboard IPS display shows the **Gateway & DNS IP** (e.g. `192.168.31.2`), active Smart Egress city/latency, and live `DN/UP` throughput sparkline. Press `SW4` (`USR`) to cycle to the Web Panel URL & RAM/CPU diagnostics page.
