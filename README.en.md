<p align="center">
  <a href="https://github.com/Nwflower/Reims-Go">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="./.github/readme/banner-dark.svg" />
      <img src="./.github/readme/banner-light.svg" width="440" alt="Reims-Go" />
    </picture>
  </a>
</p>

<p align="center">
  <strong>A macOS virtual machine for Windows. GPU-accelerated, ready out of the box.</strong>
</p>

<p align="center">
  <img src="https://img.shields.io/badge/macOS-Tahoe%2026-16182e?logo=apple&logoColor=white" alt="macOS Tahoe 26" />
  <img src="https://img.shields.io/badge/host-Windows%2010%20%7C%2011-0078D4?logo=data:image/svg%2bxml;base64,PHN2ZyB4bWxucz0iaHR0cDovL3d3dy53My5vcmcvMjAwMC9zdmciIHZpZXdCb3g9IjAgMCAyNCAyNCI+PHBhdGggZmlsbD0id2hpdGUiIGQ9Ik0wIDMuNCA5LjggMnY5LjRIMHptMTEtMS42TDI0IDB2MTEuM0gxMXpNMCAxMi42aDkuOFYyMkwwIDIwLjZ6bTExIDBoMTNWMjRsLTEzLTEuOHoiLz48L3N2Zz4=" alt="Windows 10 | 11" />
  <a href="https://github.com/Nwflower/Reims-Go/releases"><img src="https://img.shields.io/github/v/release/Nwflower/Reims-Go?label=release&color=3b8cff" alt="release" /></a>
  <a href="https://github.com/Nwflower/Reims-Go/stargazers"><img src="https://img.shields.io/github/stars/Nwflower/Reims-Go?style=flat&label=stars&logo=github&color=ffb86b" alt="GitHub stars" /></a>
  <a href="./LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-ff7a9a" alt="license Apache-2.0" /></a>
  <a href="https://discord.gg/Tj682rW5rS"><img src="https://img.shields.io/badge/Discord-Join-5865F2?logo=discord&logoColor=white" alt="Discord" /></a>
  <a href="https://qm.qq.com/q/TBmRJlVbSo"><img src="https://img.shields.io/badge/QQ%20Group-1136042744-12B7F5?logo=qq&logoColor=white" alt="QQ Group 1136042744" /></a>
  <!-- Go daily list: uncomment after making it; replace %23N with the rank
  <a href="https://github.com/trending/go?since=daily"><img src="https://img.shields.io/badge/Trending-%23N%20Go%20Repo%20of%20the%20Day-00ADD8?logo=go&logoColor=white" alt="GitHub Trending: Go Repo of the Day" /></a>
  -->
</p>

<!-- Official Trendshift badge: uncomment once https://trendshift.io/api/badge/repositories/385884 loads
<p align="center">
  <a href="https://trendshift.io/repositories/385884?utm_source=repository-badge&amp;utm_medium=badge&amp;utm_campaign=badge-repository-385884" target="_blank" rel="noopener noreferrer"><img src="https://trendshift.io/api/badge/repositories/385884" alt="Nwflower%2FReims-Go | Trendshift" width="250" height="55"/></a>
</p>
-->

<p align="center">
  <a href="https://github.com/Nwflower/Reims-Go/releases"><strong>Download</strong></a> ·
  <a href="#quick-start">Quick Start</a> ·
  <a href="#screenshots">Screenshots</a> ·
  <a href="#plugin-development">Plugins</a> ·
  <a href="./docs/roadmap.md">Roadmap</a> ·
  <a href="#organization-and-community">Community</a>
</p>

<p align="center">
  <a href="./README.md">简体中文</a> · <strong>English</strong>
</p>

<br />

<p align="center">
  <img src="./.github/readme/hero.webp" width="100%" alt="Reims-Go main window showing the VM page in light mode and the Engine page in dark mode" />
</p>

<br />

Reims-Go is a Windows desktop app for [reims-vgpu](https://github.com/steelbrain/reims-vgpu). Installing the runtime, downloading macOS, creating VMs and using them day to day all happen in one window.

> Early development. Features and UI will keep changing.

## Highlights

- **GPU acceleration**: macOS Metal graphics run on your Windows GPU through Vulkan.
- **Nothing to compile**: download one exe and run it. The app installs the runtime for you, with system proxy support and local archive import.
- **No typing during install**: installers come straight from Apple. One click in Recovery types the install command, which erases the disk and starts installing.

Once macOS is running:

- Clipboard (including images) and shared folders work both ways; drop files on the window to send them to macOS
- Type with Windows IMEs and emoji directly
- Save a restore point before updates and roll back in one click; clone a stopped VM in seconds
- Close the window and it stays in the tray, with clipboard and sharing still working
- SSH port forwarding and VS Code Remote-SSH; common tasks also work from the command line

For everything else, see the [changelog](./CHANGELOG.md).

## Screenshots

<table>
  <tr>
    <td width="50%">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="./.github/readme/host-dark.webp" />
        <img src="./.github/readme/host-light.webp" alt="Engine page" />
      </picture>
      <p align="center"><sub>Engine</sub></p>
    </td>
    <td width="50%">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="./.github/readme/vm-dark.webp" />
        <img src="./.github/readme/vm-light.webp" alt="Virtual machine page" />
      </picture>
      <p align="center"><sub>Virtual Machine</sub></p>
    </td>
  </tr>
  <tr>
    <td width="50%">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="./.github/readme/settings-dark.webp" />
        <img src="./.github/readme/settings-light.webp" alt="VM settings" />
      </picture>
      <p align="center"><sub>VM Settings</sub></p>
    </td>
    <td width="50%">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="./.github/readme/wizard-dark.webp" />
        <img src="./.github/readme/wizard-light.webp" alt="New virtual machine wizard" />
      </picture>
      <p align="center"><sub>New Virtual Machine</sub></p>
    </td>
  </tr>
</table>

## Quick Start

### Requirements

- Windows 10 / 11 (64-bit) with Intel VT-x or AMD-V enabled in BIOS
- A discrete Vulkan GPU, NVIDIA RTX series recommended
- 16 GB of RAM or more
- 150 GB of free disk space, 60 GB at minimum, ideally not on the system drive

### Install and set up

Download `reims-go.exe` from [Releases](https://github.com/Nwflower/Reims-Go/releases) and double-click it.

1. **First launch**: pick a data folder, check your PC and install the runtime. If virtualization is off, turn it on in one click and restart Windows.
2. **Create a VM**: click **+** in the sidebar, choose **Offline installer**, and set CPU, memory and disk size.
3. **Install macOS**: start the VM, then click the keyboard icon in Recovery Terminal to type the install command. When Setup Assistant appears, click **Exit recovery mode**.
4. **Install Guest Tools**: on the macOS desktop, click **Install…** on the Guest Tools row of the VM page, then run the command it shows in macOS Terminal. Clipboard, shared folders and IME input work after that.

<details>
<summary>Command line</summary>

Run `reims-go.exe` with no arguments to open the window, or with a subcommand to run it in the terminal:

```powershell
reims-go doctor | Out-Host                    # Check your PC
reims-go runtime fetch | Out-Host             # Install the runtime
reims-go installer download tahoe | Out-Host  # Download an installer (resumable)
reims-go vm create macos-tahoe | Out-Host     # Create a VM
reims-go vm start macos-tahoe | Out-Host      # Start the VM
reims-go vm stop macos-tahoe | Out-Host       # Shut down the VM
```

In PowerShell or cmd, add `| Out-Host` so the terminal waits for the command to finish. `reims-go help` lists every subcommand.

</details>

<details>
<summary>Build from source</summary>

Requires [Go](https://go.dev/dl/), [Node.js](https://nodejs.org), [pnpm](https://pnpm.io) and [Wails](https://wails.io/docs/gettingstarted/installation):

```powershell
git clone https://github.com/Nwflower/Reims-Go
cd Reims-Go
wails build
```

The binary is written to `build\bin\reims-go.exe`.

</details>

## Plugin Development

Reims-Go ships an out-of-process plugin system with zero external runtime dependencies. Browse and install plugins from the built-in **Plugins** page or import a local `.zip` archive; if a third-party plugin breaks startup, launch with `reims-go --safe-mode` to skip all third-party plugins.

- **L1 declarative plugins** (JSON + static assets): UI themes backed by the versioned [UI contract](./frontend/ui-contract.json), language packs (domain JSON + optional `.woff2` fonts), VM templates, runtime sources, input filters and rule hooks.
- **L3 sidecar plugins** (standalone executables in any language): one isolated process per plugin speaking `Content-Length`-framed JSON-RPC 2.0 over stdin/stdout for custom guest drivers (such as non-macOS VMs), lifecycle hooks, custom commands and diagnostics; Go authors can use the zero-dependency SDK in [`pkg/pluginsdk`](./pkg/pluginsdk).
- **Declarative UI extensions**: render native plugin settings from `settings` JSON Schema and contribute menu items, cards and status items to declared host slots.

<details>
<summary>Plugin development CLI</summary>

```powershell
reims-go plugin link <dir> | Out-Host                                             # Link a local plugin directory for development
reims-go plugin doctor --contract frontend/ui-contract.json <dir|zip> | Out-Host  # Run static security, manifest and UI contract checks
reims-go plugin locale init ja-JP --out <dir> | Out-Host                          # Scaffold a language pack
reims-go plugin locale check <dir> | Out-Host                                     # Validate language pack coverage and syntax
reims-go plugin pack <dir> | Out-Host                                             # Verify and pack a .zip with SHA256SUMS (optional --sign-key)
reims-go plugin search | Out-Host                                                 # Browse the official plugin market
```

</details>

- Full architecture, `plugin.json` manifest reference, permission tiers and protocol spec: [`docs/plugin-architecture.md`](./docs/plugin-architecture.md)
- Official plugin market index and submissions: [`reims-go/plugins`](https://github.com/reims-go/plugins)

## Organization and Community

- **GitHub Organization**: [`reims-go`](https://github.com/reims-go) — Maintains the official plugin market index ([`reims-go/plugins`](https://github.com/reims-go/plugins)) and ecosystem repositories; the desktop launcher repository lives at [`Nwflower/Reims-Go`](https://github.com/Nwflower/Reims-Go)
- **Discord**: [Join the Discord server](https://discord.gg/Tj682rW5rS) — Bilingual chat, troubleshooting, hardware compatibility reports, alpha testing and plugin development
- **QQ Group**: [1136042744](https://qm.qq.com/q/TBmRJlVbSo) — Chinese community chat and feedback

## License & Notice

- Reims-Go is licensed under [Apache-2.0](./LICENSE). Runtime components such as QEMU ship as separate programs; their licenses are in [`NOTICE.md`](./NOTICE.md), and every runtime release includes the matching source.
- Reims-Go contains no Apple system files; installers are downloaded from Apple on your machine. **The macOS license only permits virtualization on Apple hardware**, so assess your own compliance on other hardware. This project is not affiliated with Apple Inc.; macOS is a registered trademark of Apple Inc.

## Links

- [LINUX DO](https://linux.do/) — Community forum

<br />

## Star History

<a href="https://www.star-history.com/#Nwflower/Reims-Go&Date">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/svg?repos=Nwflower/Reims-Go&type=Date&theme=dark" />
    <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/svg?repos=Nwflower/Reims-Go&type=Date" />
    <img alt="Star History Chart" src="https://api.star-history.com/svg?repos=Nwflower/Reims-Go&type=Date" />
  </picture>
</a>
