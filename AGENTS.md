# Clack

- Keep the Go client fast and match Slack's UI, shortcuts, icons and behavior. Check [ReDocumented](https://vs.izie.top/redocumented/llms.txt) and Slack's client when unsure.
- Keep existing Slick and Taut JavaScript plugins working unmodified. Fix shared compatibility issues at the source.
- Use logs and focused regression tests to track down bugs. Back performance claims with before-and-after measurements on the same workload.
- Run builds and test suites in GitHub Actions. Format locally, push conventional commits to main and inspect failures with `gh run view <id> --log-failed`.
- Use synthetic data for tests. Follow [Hack Club's scraping policy](https://news.hackclub.com/news/scraping-use-policy/) when working with live Slack.
