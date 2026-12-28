import type { StorybookConfig } from "@storybook/nextjs-vite";

const config: StorybookConfig = {
  stories: ["../src/**/*.mdx", "../src/**/*.stories.@(js|jsx|mjs|ts|tsx)"],
  addons: ["@storybook/addon-docs", "@storybook/addon-a11y"],
  framework: {
    name: "@storybook/nextjs-vite",
    options: {},
  },
  staticDirs: ["../public"],
  storySorts: [
    {
      order: [
        "Storybook",
        "Foundations",
        "News",
        "Customization",
        "Statistikk",
        "Video",
        ["Dokumentasjon", "Primitives", "Patterns", "Pages"],
      ],
    },
  ],
};

export default config;
