import { defineConfig } from "vite";
import base from "./vite.config";

const local = {
  host: "127.0.0.1",
  port: 4190,
  strictPort: true,
  proxy: {
    "/console/api/v1/": {
      target: "http://127.0.0.1:4181",
      rewrite: (path: string) => path.slice(8),
    },
  },
};

export default defineConfig({
  ...base,
  base: "/console/",
  publicDir: false,
  server: {
    ...local,
    cors: false,
    fs: {
      deny: [
        ".env*",
        "*.{crt,pem,key}",
        "**/.git/**",
        "**/collector/**",
        "**/preview-data.json*",
      ],
    },
  },
  preview: local,
  build: { ...base.build, outDir: "dist-console", emptyOutDir: true },
  plugins: [
    base.plugins,
    {
      name: "console-shell",
      transformIndexHtml: {
        order: "pre",
        handler: (html) =>
          html.replace(
            /<link rel="(?:manifest|icon|apple-touch-icon)"[^>]*>/g,
            "",
          ),
      },
    },
  ],
});
