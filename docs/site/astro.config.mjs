import starlight from "@astrojs/starlight";
import { defineConfig } from "astro/config";

import { base, site } from "./site.config.mjs";

export default defineConfig({
  site,
  base,
  trailingSlash: "always",
  integrations: [
    starlight({
      title: "PenguPool AI",
      description: "Run the coding agents you already use as one team, on your Mac or a Linux server, and answer what waits on you from the app or your phone.",
      logo: { src: "./src/assets/logo.svg" },
      favicon: "/favicon.svg",
      customCss: ["./src/styles/theme.css"],
      social: [{ icon: "github", label: "GitHub", href: "https://github.com/nduwork/pengupool-ai" }],
      lastUpdated: false,
      sidebar: [
        { label: "Start here", items: ["overview", "install", "getting-started"] },
        { label: "Use PenguPool", items: ["guide", "harnesses", "phone"] },
        { label: "Reference", items: ["cli", "troubleshooting", "design"] },
        { label: "Project", items: ["contributing", "changelog"] },
      ],
    }),
  ],
});
