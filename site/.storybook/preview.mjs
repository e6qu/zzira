export default {
  initialGlobals: { theme: 'light' },
  globalTypes: {
    theme: {
      description: 'ZZIRA color theme',
      toolbar: { title: 'Theme', icon: 'paintbrush', items: ['light', 'dark'], dynamicTitle: true },
    },
  },
  decorators: [
    (story, context) => {
      document.documentElement.dataset.theme = context.globals.theme;
      return story();
    },
  ],
  parameters: { backgrounds: { disable: true } },
};
