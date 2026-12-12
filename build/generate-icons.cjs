const { mkdir, readFile, writeFile } = require("node:fs/promises");
const { dirname, resolve } = require("node:path");
const sharp = require("sharp");

const root = resolve(__dirname, "..");
const extensionSizes = [16, 32, 48, 96, 128];
const trayColors = {
  ready: "#10B981",
  warning: "#F59E0B",
  error: "#F43F5E",
};

function rasterize(svg, size) {
  const sizedSvg = svg.replace(/<svg\b[^>]*>/, (opening) => {
    const attrs = opening.slice(0, -1).replace(/\s(?:width|height)="[^"]*"/g, "");
    return attrs + ' width="' + size + '" height="' + size + '">';
  });
  return sharp(Buffer.from(sizedSvg)).png().toBuffer();
}

function addTrayBadge(svg, color) {
  // Map the 45-degree midpoint of the small tab's bottom-right arc into its viewBox.
  const offset = 4.5 / Math.SQRT2;
  const cx = 24 + (37.25 + offset - 24.2) * 1.19;
  const cy = 24 + (36 + offset - 25.5) * 1.19;
  const badge = `<g transform="translate(${cx} ${cy}) scale(0.375)">
    <circle r="15" fill="#FFFFFF"/>
    <circle r="11.5" fill="${color}"/>
  </g>`;
  return svg.replace("</svg>", "  " + badge + "\n</svg>");
}

async function main() {
  const [master, small] = await Promise.all([
    readFile(resolve(root, "assets/logo-white.svg"), "utf8"),
    readFile(resolve(root, "assets/logo-white-small.svg"), "utf8"),
  ]);

  // Shift every tray state one output pixel left to leave room for the white ring.
  const tray = small.replace('viewBox="0 0 48 48"', 'viewBox="1.5 0 48 48"');
  const outputs = [
    { path: "build/appicon.png", svg: master, size: 1024 },
    ...extensionSizes.map((size) => ({
      path: "extension/public/icon/" + size + ".png",
      svg: size === 16 ? small : master,
      size,
    })),
    { path: "assets/tray/default.png", svg: tray, size: 32 },
    ...Object.entries(trayColors).map(([status, color]) => ({
      path: `assets/tray/${status}.png`,
      svg: addTrayBadge(tray, color),
      size: 32,
    })),
  ];

  const images = await Promise.all(outputs.map(({ svg, size }) => rasterize(svg, size)));
  for (const [index, output] of outputs.entries()) {
    const destination = resolve(root, output.path);
    await mkdir(dirname(destination), { recursive: true });
    await writeFile(destination, images[index]);
  }
}

main().catch((error) => {
  console.error(error.message);
  process.exitCode = 1;
});
