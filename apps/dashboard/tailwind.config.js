/** @type {import('tailwindcss').Config} */
module.exports = {
  content: [
    "./app/**/*.{ts,tsx}",
    "./components/**/*.{ts,tsx}",
    "./lib/**/*.{ts,tsx}",
  ],
  theme: {
    extend: {
      colors: {
        base: "#06131D",
        surface: "#0A1D2A",
        raised: "#0F2938",
        line: "#1D4357",
        "line-soft": "#153346",
        ink: "#DCE9EF",
        muted: "#89A4B2",
        signal: "#F5A623",
        "signal-bright": "#FFC15E",
        mint: "#55D6A9",
        coral: "#F0736A",
        sky: "#6FB6E0",
      },
      fontFamily: {
        sans: ["var(--font-body)", "system-ui", "sans-serif"],
        display: ["var(--font-display)", "var(--font-body)", "sans-serif"],
      },
      letterSpacing: {
        tightest: "-0.045em",
      },
      boxShadow: {
        panel: "0 24px 60px -32px rgba(0, 0, 0, 0.9)",
      },
      keyframes: {
        "pulse-ring": {
          "0%": { transform: "scale(0.55)", opacity: "0.9" },
          "80%, 100%": { transform: "scale(2.4)", opacity: "0" },
        },
        "slide-in": {
          from: { transform: "translateX(24px)", opacity: "0" },
          to: { transform: "translateX(0)", opacity: "1" },
        },
        blink: {
          "0%, 100%": { opacity: "1" },
          "50%": { opacity: "0.25" },
        },
      },
      animation: {
        "pulse-ring": "pulse-ring 1.6s ease-out infinite",
        "slide-in": "slide-in 180ms ease-out",
        blink: "blink 1.8s ease-in-out infinite",
      },
    },
  },
  plugins: [],
};
