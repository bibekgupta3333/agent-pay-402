import { defineConfig, globalIgnores } from "eslint/config";
import nextVitals from "eslint-config-next/core-web-vitals";
import nextTypeScript from "eslint-config-next/typescript";

export default defineConfig([
  ...nextVitals,
  ...nextTypeScript,
  {
    files: ["**/*.{ts,tsx}"],
    rules: {
      "no-restricted-globals": [
        "error",
        "parseFloat",
      ],
      "no-restricted-syntax": [
        "error",
        {
          selector: "CallExpression[callee.name='Number'], MemberExpression[property.name='parseFloat'], MemberExpression[property.value='parseFloat']",
          message: "Keep atomic money amounts in integer units and format them with BigInt.",
        },
      ],
    },
  },
  globalIgnores([".next/**", "next-env.d.ts"]),
]);
