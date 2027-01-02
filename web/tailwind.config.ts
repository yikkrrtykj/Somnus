import type { Config } from "tailwindcss";

export default {
  content: ["./index.html", "./src/**/*.{ts,tsx}"],
  darkMode: "class",
  theme: {
    extend: {
      colors: {
        // UI-DESIGN-SYSTEM 3.1 (canvases use the same values: src/lib/palette.ts).
        // One plain dark grey: the page and the areas on it share it (0, 1);
        // 2 is for menus, hover and fields' buttons, 3 for lines.
        bg: { 0: "#151515", 1: "#151515", 2: "#1F1F1F", 3: "#333333" },
        // Text greys, without a blue tint.
        slate: { 50: "#F2F2F2", 100: "#F2F2F2", 200: "#DEDEDE", 300: "#C8C8C8", 400: "rgb(var(--grey-400) / <alpha-value>)", 500: "rgb(var(--grey-500) / <alpha-value>)", 600: "rgb(var(--grey-600) / <alpha-value>)", 700: "#4A4A4A" },
        // Selection, links, focus.
        sky: { 200: "#BFD9F0", 300: "#9CC6EA", 400: "#6FA8DC", 500: "#4F8CC4", 600: "#3A73A8", 700: "#2F5F8C", 900: "#1D3A55", 950: "#142637" },
        // Only what is wrong has a colour. alarm: a filled area with white text.
        state: {
          normal: "#DEDEDE",
          degraded: "#E8A93A",
          critical: "#F2554A",
          alarm: "#C93A30",
          stale: "#A794E0",
          unknown: "#8C8C8C",
          unconfigured: "#9C9C9C",
        },
        // An address somebody uses, on the DHCP map (only there: elsewhere what
        // works has no colour).
        inuse: "#5FA877",
        traffic: { down: "#6FA8DC", up: "#B9AFA0" },
      },
      // Lightly rounded, the sizes are in index.css.
      borderRadius: { DEFAULT: "var(--round)", sm: "var(--round-sm)", lg: "var(--round-lg)" },
      fontFamily: {
        sans: ["system-ui", "-apple-system", "Segoe UI", "Noto Sans SC", "PingFang SC", "Microsoft YaHei", "sans-serif"],
        mono: ["ui-monospace", "SFMono-Regular", "Menlo", "Consolas", "monospace"],
      },
    },
  },
  plugins: [],
} satisfies Config;
