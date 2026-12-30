export async function appPageHtml(): Promise<string> {
  throw new Error('--from-app is not supported in Clack; omit it to fetch from Slack CDN');
}
