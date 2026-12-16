const config = {
  stories: ['../stories/**/*.stories.js'],
  framework: '@storybook/html-vite',
  viteFinal: config => ({ ...config, publicDir: false }),
  staticDirs: [{ from: '../../web/static/css', to: '/zzira-css' }],
};
export default config;
