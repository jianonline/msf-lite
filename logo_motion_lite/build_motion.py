#!/usr/bin/env python3
"""生成 MSF Lite 主版 logo 的动画 WebP。

逐帧计算入场动画的关键帧（与 msf-lite-orbit-weave.svg 的 CSS 动画同构），
每帧输出一个静态 SVG，用 macOS qlmanage 渲染为透明 PNG，再用 ffmpeg 合成
透明动画 WebP。这样不依赖浏览器的 CSS 动画支持，README/任意查看器都能播放。
"""
import math
import os
import shutil
import subprocess
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
FRAMES = os.path.join(HERE, "_motion_frames")
OUT = os.path.join(HERE, "exports", "motion")
FPS = 20
DURATION = 2.2
N = int(FPS * DURATION)
SIZE = 664  # 与原版 webp 同尺寸


def lerp(a, b, t):
    t = max(0.0, min(1.0, t))
    return a + (b - a) * t


def keys(p, table):
    """线性关键帧插值：table = [(progress, value), ...]，按 progress 升序。"""
    if p <= table[0][0]:
        return table[0][1]
    for (p0, v0), (p1, v1) in zip(table, table[1:]):
        if p <= p1:
            return lerp(v0, v1, (p - p0) / (p1 - p0))
    return table[-1][1]


def frame_svg(p):
    # final-mark 揭幕
    opacity = keys(p, [(0, 0), (0.64, 0), (0.70, 0.34), (0.81, 1), (1, 1)])
    scale = keys(p, [(0, 0.965), (0.64, 0.965), (0.70, 0.985),
                     (0.81, 1.008), (0.90, 1.0015), (1, 1)])
    radius = keys(p, [(0, 0), (0.64, 0), (0.70, 200), (0.81, 560),
                      (0.90, 860), (1, 900)])
    # 丝带舞台显隐
    ribbons = keys(p, [(0, 0), (0.03, 0), (0.08, 1), (0.79, 1),
                       (0.88, 0), (1, 0)])
    # 轨道旋转
    orbit_b = keys(p, [(0, -11), (0.18, -5), (0.45, 4.5), (0.61, 8), (1, 8)])
    orbit_c = keys(p, [(0, 11), (0.21, 5), (0.48, -4.5), (0.64, -8), (1, -8)])
    weave_b = keys(p, [(0, 2.8), (0.40, 2.8), (0.70, 0), (1, 0)])
    weave_c = keys(p, [(0, -2.8), (0.43, -2.8), (0.73, 0), (1, 0)])
    # 虚线推进
    orbit_off = keys(p, [(0, 1.15), (0.10, 0.95), (0.34, 0.12),
                         (0.47, -0.28), (0.55, -0.48), (1, -0.48)])
    orbit_dash_op = keys(p, [(0, 0), (0.04, 0), (0.10, 1), (0.34, 1),
                             (0.47, 0.54), (0.55, 0), (1, 0)])
    weave_off = keys(p, [(0, 1.12), (0.44, 1), (0.69, 0), (1, 0)])
    weave_dash_op = keys(p, [(0, 0), (0.40, 0), (0.44, 1), (0.69, 1),
                             (0.76, 0.46), (0.83, 0), (1, 0)])

    def dash(path_len, offset):
        return (f'stroke-dasharray="{path_len} 1.2" '
                f'stroke-dashoffset="{offset:.4f}" opacity="{path_len and 1:.0f}"')

    return f'''<svg xmlns="http://www.w3.org/2000/svg" width="1024" height="1024" viewBox="0 0 1024 1024" fill="none">
<defs>
<linearGradient id="blue" x1="180" y1="250" x2="860" y2="790" gradientUnits="userSpaceOnUse"><stop stop-color="#0735B8"/><stop offset="0.26" stop-color="#1158DA"/><stop offset="0.52" stop-color="#0A8AE8"/><stop offset="0.76" stop-color="#05C6F2"/><stop offset="1" stop-color="#00F0F8"/></linearGradient>
<linearGradient id="cyan" x1="1010" y1="250" x2="560" y2="1000" gradientUnits="userSpaceOnUse"><stop stop-color="#00F0F8"/><stop offset="0.38" stop-color="#05C6F2"/><stop offset="0.72" stop-color="#0A8AE8"/><stop offset="1" stop-color="#0735B8"/></linearGradient>
<linearGradient id="og" x1="180" y1="640" x2="960" y2="640" gradientUnits="userSpaceOnUse"><stop stop-color="#2A6FE4" stop-opacity="0"/><stop offset="0.22" stop-color="#2A7AEA" stop-opacity="0.30"/><stop offset="0.5" stop-color="#069FE9" stop-opacity="0.42"/><stop offset="0.78" stop-color="#03CBF2" stop-opacity="0.30"/><stop offset="1" stop-color="#00F0F8" stop-opacity="0"/></linearGradient>
<radialGradient id="ng"><stop stop-color="#FFFFFF" stop-opacity="0.95"/><stop offset="0.32" stop-color="#A8F8FF" stop-opacity="0.7"/><stop offset="1" stop-color="#00D9FF" stop-opacity="0"/></radialGradient>
<filter id="glow" x="-200%" y="-200%" width="500%" height="500%" color-interpolation-filters="sRGB"><feGaussianBlur stdDeviation="9"/></filter>
<filter id="shadow" x="-24%" y="-24%" width="148%" height="160%" color-interpolation-filters="sRGB"><feDropShadow dx="0" dy="10" stdDeviation="8" flood-color="#00246C" flood-opacity="0.24"/></filter>
<path id="spine" d="M218 720 C222 480 216 336 252 268 C277 220 322 208 360 230 C408 258 478 386 523 482 C548 538 569 578 594 578 C620 578 646 536 678 476 C729 380 800 268 840 248 C877 230 918 248 930 292 C942 340 936 502 926 640"/>
<clipPath id="reveal"><circle cx="594" cy="573" r="{radius:.1f}"/></clipPath>
</defs>
<g opacity="{ribbons:.3f}">
  <g transform="rotate({orbit_b:.2f} 512 512)" opacity="{orbit_dash_op:.3f}">
    <path d="M208 614 C315 331 652 293 885 459 C1061 585 893 868 650 946 C429 1017 226 854 322 651 C408 470 670 421 941 576" fill="none" stroke="url(#blue)" stroke-width="42" stroke-linecap="round" pathLength="1" stroke-dasharray="0.28 1.2" stroke-dashoffset="{orbit_off:.3f}" filter="url(#shadow)"/>
  </g>
  <g transform="rotate({orbit_c:.2f} 512 512)" opacity="{orbit_dash_op:.3f}">
    <path d="M1046 614 C939 331 602 293 369 459 C193 585 361 868 604 946 C825 1017 1028 854 932 651 C846 470 584 421 313 576" fill="none" stroke="url(#cyan)" stroke-width="42" stroke-linecap="round" pathLength="1" stroke-dasharray="0.28 1.2" stroke-dashoffset="{orbit_off:.3f}" filter="url(#shadow)"/>
  </g>
  <g transform="rotate({weave_b:.2f} 512 512)" opacity="{weave_dash_op:.3f}">
    <path d="M641 513 C599 477 550 406 490 330 C428 251 375 207 326 221 C278 236 259 306 251 413 C239 575 258 704 327 801 C403 908 514 967 640 972" fill="none" stroke="url(#blue)" stroke-width="64" stroke-linecap="round" pathLength="1" stroke-dasharray="1 1.2" stroke-dashoffset="{weave_off:.3f}" filter="url(#shadow)"/>
  </g>
  <g transform="rotate({weave_c:.2f} 512 512)" opacity="{weave_dash_op:.3f}">
    <path d="M641 513 C684 446 735 366 798 295 C852 234 902 208 947 223 C993 239 1011 309 1012 414 C1015 576 997 704 927 803 C850 912 756 968 640 972" fill="none" stroke="url(#cyan)" stroke-width="64" stroke-linecap="round" pathLength="1" stroke-dasharray="1 1.2" stroke-dashoffset="{weave_off:.3f}" filter="url(#shadow)"/>
  </g>
</g>
<g opacity="{opacity:.3f}" transform="translate(594 573) scale({scale:.4f}) translate(-594 -573)" clip-path="url(#reveal)">
  <path d="M190 622 C214 806 372 884 574 884 C776 884 934 806 958 622" stroke="url(#og)" stroke-width="9" stroke-linecap="round" fill="none"/>
  <use href="#spine" stroke="#05246A" stroke-opacity="0.13" stroke-width="108" stroke-linecap="round" fill="none" filter="url(#glow)"/>
  <use href="#spine" stroke="url(#blue)" stroke-width="86" stroke-linecap="round" fill="none"/>
  <use href="#spine" stroke="#DFFBFF" stroke-opacity="0.42" stroke-width="7" stroke-linecap="round" fill="none" transform="translate(-8 -14)"/>
  <g fill="#E6FCFF"><circle cx="252" cy="268" r="9"/><circle cx="360" cy="230" r="7"/><circle cx="523" cy="482" r="9"/><circle cx="678" cy="476" r="9"/><circle cx="840" cy="248" r="8"/><circle cx="930" cy="292" r="7"/></g>
  <circle cx="594" cy="578" r="42" fill="url(#ng)" filter="url(#glow)"/>
  <circle cx="594" cy="578" r="13" fill="#FFFFFF"/>
</g>
</svg>'''


def main():
    if os.path.isdir(FRAMES):
        shutil.rmtree(FRAMES)
    os.makedirs(FRAMES)
    os.makedirs(OUT, exist_ok=True)

    for i in range(N + 1):
        p = i / N
        svg = frame_svg(p)
        with open(os.path.join(FRAMES, f"frame_{i:03d}.svg"), "w", encoding="utf-8") as f:
            f.write(svg)
    # qlmanage 一次吃多张，输出到同一目录
    svgs = [os.path.join(FRAMES, f"frame_{i:03d}.svg") for i in range(N + 1)]
    cmd = ["qlmanage", "-t", "-s", str(SIZE), "-o", FRAMES] + svgs
    subprocess.run(cmd, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, check=True)
    pngs = [os.path.join(FRAMES, f"frame_{i:03d}.svg.png") for i in range(N + 1)]
    missing = [p for p in pngs if not os.path.exists(p)]
    if missing:
        print("missing frames:", len(missing), file=sys.stderr)
        sys.exit(1)

    out_webp = os.path.join(OUT, "msf-lite-mark-motion.webp")
    ffmpeg = [
        "ffmpeg", "-y", "-framerate", str(FPS),
        "-i", os.path.join(FRAMES, "frame_%03d.svg.png"),
        "-c:v", "libwebp", "-lossless", "0", "-q:v", "82",
        "-pix_fmt", "yuva420p", "-loop", "0",
        out_webp,
    ]
    subprocess.run(ffmpeg, check=True, stdout=subprocess.DEVNULL)
    print("OK", out_webp, os.path.getsize(out_webp), "bytes")


if __name__ == "__main__":
    main()
