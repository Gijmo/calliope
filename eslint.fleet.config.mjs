import { existsSync } from "node:fs";
import js from "@eslint/js";
import jsxA11y from "eslint-plugin-jsx-a11y";
import tseslint from "typescript-eslint";

const gijmoInstalled = existsSync(
  new URL("./node_modules/@gijmo/ui/package.json", import.meta.url),
);
const gijmo = gijmoInstalled
  ? (await import("@gijmo/ui/eslint")).default
  : undefined;

const gijmoConfigs = gijmo
  ? [
      // package's own `eslint .` runs with the package as cwd.
      { ignores: ["**/public/**", "public/**"] },
      ...gijmo.configs.recommended,
      {
        files: ["**/__tests__/**/*.{ts,tsx}"],
        rules: {
          "gijmo/serif-face-scope": "off",
          "gijmo/font-size-token": "off",
          "gijmo/spacing-token": "off",
          "gijmo/status-not-color-alone": "off",
        },
      },
      {
        files: ["**/__tests__/eslint/**", "**/scripts/**"],
        rules: Object.fromEntries(
          Object.keys(gijmo.rules).map((r) => [`gijmo/${r}`, "off"]),
        ),
      },
    ]
  : [];

export default tseslint.config(
  {
    ignores: [
      "**/.next/**",
      "**/dist/**",
      "**/node_modules/**",
      "**/*.config.*",
      "**/next-env.d.ts",
    ],
  },
  js.configs.recommended,
  ...tseslint.configs.strictTypeChecked,
  ...tseslint.configs.stylisticTypeChecked,
  ...gijmoConfigs,
  {
    files: ["**/*.{jsx,tsx}"],
    ...jsxA11y.flatConfigs.recommended,
  },
  {
    files: ["**/*.{jsx,tsx}"],
    rules: { "jsx-a11y/no-autofocus": ["error", { ignoreNonDOM: true }] },
  },
  {
    languageOptions: {
      parserOptions: {
        projectService: true,
        tsconfigRootDir: import.meta.dirname,
      },
    },
  },
  {
    files: ["apps/*/src/**/*.{ts,tsx}", "packages/*/src/**/*.{ts,tsx}"],
    rules: {
      "no-restricted-imports": [
        "error",
        {
          patterns: [
            {
              regex: "(^|/)__tests__(/|$)",
              message:
                "src/ must not import from __tests__/ — .dockerignore drops it from the image build; keep a fixture the runtime needs beside the code.",
            },
          ],
        },
      ],
    },
  },
);
