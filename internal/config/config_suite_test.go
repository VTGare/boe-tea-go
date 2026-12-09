package config

import (
	"os"
	"path/filepath"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestConfigUnit(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Config Unit Suite")
}

var _ = BeforeSuite(func() {
	keys := []string{
		"POSTGRES_DSN", "PGHOST_X",
		"BOETEA_DISCORD_TOKEN", "BOETEA_DISCORD_AUTHOR_ID", "BOETEA_DISCORD_DEV_GUILD_ID",
		"BOETEA_STORE_BACKEND", "BOETEA_POSTGRES_DSN",
		"BOETEA_PIXIV_AUTH_TOKEN", "BOETEA_PIXIV_REFRESH_TOKEN", "BOETEA_PIXIV_PROXY_HOST",
		"BOETEA_SAUCENAO_KEY", "BOETEA_SENTRY_DSN",
		"BOETEA_MEDIA_MAX_CONCURRENT", "BOETEA_MEDIA_SPOOL_DIR", "BOETEA_PPROF_PORT",
		"BOETEA_QUOTES_FILE",
	}

	for _, key := range keys {
		if val, ok := os.LookupEnv(key); ok {
			DeferCleanup(os.Setenv, key, val)
			Expect(os.Unsetenv(key)).To(Succeed())
		} else {
			DeferCleanup(os.Unsetenv, key)
		}
	}
})

func writeTempConfig(content string) string {
	f, err := os.CreateTemp("", "config-*.json")
	Expect(err).NotTo(HaveOccurred())

	_, err = f.WriteString(content)
	Expect(err).NotTo(HaveOccurred())
	Expect(f.Close()).To(Succeed())

	DeferCleanup(os.Remove, f.Name())

	return f.Name()
}

func setenv(key, value string) {
	Expect(os.Setenv(key, value)).To(Succeed())
	DeferCleanup(os.Unsetenv, key)
}

var _ = Describe("Environment", func() {
	It("loads everything from the environment without a config file", func() {
		setenv("BOETEA_DISCORD_TOKEN", "token")
		setenv("BOETEA_DISCORD_AUTHOR_ID", "1")
		setenv("BOETEA_STORE_BACKEND", "postgres")
		setenv("BOETEA_POSTGRES_DSN", "postgres://env/db")
		setenv("BOETEA_PIXIV_AUTH_TOKEN", "auth")
		setenv("BOETEA_PIXIV_REFRESH_TOKEN", "refresh")
		setenv("BOETEA_PIXIV_PROXY_HOST", "https://proxy")
		setenv("BOETEA_SAUCENAO_KEY", "sauce")
		setenv("BOETEA_SENTRY_DSN", "sentry")
		setenv("BOETEA_MEDIA_MAX_CONCURRENT", "3")
		setenv("BOETEA_MEDIA_SPOOL_DIR", "/spool")
		setenv("BOETEA_PPROF_PORT", "16060")

		cfg, err := Load(filepath.Join(GinkgoT().TempDir(), "missing.json"))
		Expect(err).NotTo(HaveOccurred())

		Expect(*cfg.Discord).To(Equal(Discord{Token: "token", AuthorID: "1"}))
		Expect(*cfg.Pixiv).To(Equal(Pixiv{AuthToken: "auth", RefreshToken: "refresh", ProxyHost: "https://proxy"}))
		Expect(cfg.SauceNAO).To(Equal("sauce"))
		Expect(cfg.Sentry).To(Equal("sentry"))
		Expect(*cfg.Media).To(Equal(Media{MaxConcurrent: 3, SpoolDir: "/spool"}))
		Expect(cfg.Debug.PprofPort).To(Equal(16060))

		dsn, err := cfg.PostgresDSN()
		Expect(err).NotTo(HaveOccurred())
		Expect(dsn).To(Equal("postgres://env/db"))
	})

	It("lets set variables win over the file, even empty ones", func() {
		setenv("BOETEA_DISCORD_TOKEN", "env-token")
		setenv("BOETEA_DISCORD_DEV_GUILD_ID", "")

		cfg, err := Load(writeTempConfig(`{"discord": {"token": "file-token", "author_id": "1", "dev_guild_id": "123"}}`))
		Expect(err).NotTo(HaveOccurred())

		Expect(*cfg.Discord).To(Equal(Discord{Token: "env-token", AuthorID: "1"}))
	})

	It("resets integer settings to zero when overridden with an empty env var", func() {
		setenv("BOETEA_PPROF_PORT", "")
		setenv("BOETEA_MEDIA_MAX_CONCURRENT", "")

		cfg, err := Load(writeTempConfig(`{"debug": {"pprof_port": 16060}, "media": {"max_concurrent": 4}}`))
		Expect(err).NotTo(HaveOccurred())

		Expect(cfg.Debug.PprofPort).To(Equal(0))
		Expect(cfg.Media.MaxConcurrent).To(Equal(0))
	})

	It("rejects numbers that don't parse", func() {
		setenv("BOETEA_PPROF_PORT", "abc")

		_, err := Load(writeTempConfig(`{}`))
		Expect(err).To(MatchError(ContainSubstring("BOETEA_PPROF_PORT")))
	})

	It("fails on a config file that doesn't parse", func() {
		_, err := Load(writeTempConfig(`{`))
		Expect(err).To(HaveOccurred())
	})
})

var _ = Describe("Quotes", func() {
	writeQuotes := func(content string) string {
		path := filepath.Join(GinkgoT().TempDir(), "quotes.json")
		Expect(os.WriteFile(path, []byte(content), 0o600)).To(Succeed())

		return path
	}

	It("adds the quotes file to the config's quotes", func() {
		setenv("BOETEA_QUOTES_FILE", writeQuotes(`[{"content": "from file", "nsfw": true}]`))

		cfg, err := Load(writeTempConfig(`{"quotes": [{"content": "from config"}]}`))
		Expect(err).NotTo(HaveOccurred())

		Expect(cfg.Quotes).To(Equal([]*Quote{{Content: "from config"}, {Content: "from file", NSFW: true}}))
		Expect(cfg.RandomQuote(false)).To(Equal("from config"))
	})

	It("fails when BOETEA_QUOTES_FILE names a missing file", func() {
		setenv("BOETEA_QUOTES_FILE", filepath.Join(GinkgoT().TempDir(), "missing.json"))

		_, err := Load(writeTempConfig(`{}`))
		Expect(err).To(HaveOccurred())
	})

	It("has no quotes without either source", func() {
		cfg, err := Load(writeTempConfig(`{}`))
		Expect(err).NotTo(HaveOccurred())

		Expect(cfg.RandomQuote(true)).To(BeEmpty())
	})

	It("picks randomly across multiple quotes and filters NSFW quotes when safe", func() {
		cfg, err := Load(writeTempConfig(`{"quotes": [
			{"content": "safe-1"},
			{"content": "safe-2"},
			{"content": "nsfw-1", "nsfw": true}
		]}`))
		Expect(err).NotTo(HaveOccurred())

		seenSafe := make(map[string]bool)
		for range 100 {
			q := cfg.RandomQuote(false)
			Expect(q).To(Or(Equal("safe-1"), Equal("safe-2")))
			seenSafe[q] = true
		}
		Expect(seenSafe).To(HaveLen(2))

		seenAll := make(map[string]bool)
		for range 200 {
			q := cfg.RandomQuote(true)
			Expect(q).To(Or(Equal("safe-1"), Equal("safe-2"), Equal("nsfw-1")))
			seenAll[q] = true
		}
		Expect(seenAll).To(HaveLen(3))
	})
})

var _ = Describe("Discord", func() {
	It("parses the dev guild ID", func() {
		cfg, err := Load(writeTempConfig(`{"discord": {"token": "t", "author_id": "a", "dev_guild_id": "123"}}`))

		Expect(err).NotTo(HaveOccurred())
		Expect(cfg.Discord.DevGuildID).To(Equal("123"))
	})

	It("leaves the dev guild ID empty when unset", func() {
		cfg, err := Load(writeTempConfig(`{"discord": {"token": "t", "author_id": "a"}}`))

		Expect(err).NotTo(HaveOccurred())
		Expect(cfg.Discord.DevGuildID).To(BeEmpty())
	})
})

var _ = Describe("PostgresDSN", func() {
	It("resolves store.postgres.dsn when backend is empty", func() {
		cfg, err := Load(writeTempConfig(`{"store": {"postgres": {"dsn": "postgres://u:p@h/db"}}}`))
		Expect(err).NotTo(HaveOccurred())

		dsn, err := cfg.PostgresDSN()
		Expect(err).NotTo(HaveOccurred())
		Expect(dsn).To(Equal("postgres://u:p@h/db"))
	})

	It("resolves store.postgres.dsn when backend is postgres", func() {
		cfg, err := Load(writeTempConfig(`{"store": {"backend": "postgres", "postgres": {"dsn": "postgres://u:p@h/db"}}}`))
		Expect(err).NotTo(HaveOccurred())

		dsn, err := cfg.PostgresDSN()
		Expect(err).NotTo(HaveOccurred())
		Expect(dsn).To(Equal("postgres://u:p@h/db"))
	})

	It("rejects unsupported backends and missing DSNs", func() {
		cfg, err := Load(writeTempConfig(`{"store": {"backend": "mongo", "postgres": {"dsn": "postgres://u:p@h/db"}}}`))
		Expect(err).NotTo(HaveOccurred())
		_, err = cfg.PostgresDSN()
		Expect(err).To(MatchError(ContainSubstring(`unsupported store backend "mongo"`)))

		cfg, err = Load(writeTempConfig(`{"store": {"backend": "sqlite"}}`))
		Expect(err).NotTo(HaveOccurred())
		_, err = cfg.PostgresDSN()
		Expect(err).To(MatchError(ContainSubstring(`unsupported store backend "sqlite"`)))

		cfg, err = Load(writeTempConfig(`{"store": {"backend": "postgres"}}`))
		Expect(err).NotTo(HaveOccurred())
		_, err = cfg.PostgresDSN()
		Expect(err).To(HaveOccurred())

		cfg, err = Load(writeTempConfig(`{}`))
		Expect(err).NotTo(HaveOccurred())
		_, err = cfg.PostgresDSN()
		Expect(err).To(HaveOccurred())
	})

	It("lets POSTGRES_DSN env win over the file", func() {
		setenv("POSTGRES_DSN", "postgres://env/x")

		cfg, err := Load(writeTempConfig(`{"store": {"backend": "postgres",
			"postgres": {"dsn": "postgres://file/x"}}}`))
		Expect(err).NotTo(HaveOccurred())

		dsn, err := cfg.PostgresDSN()
		Expect(err).NotTo(HaveOccurred())
		Expect(dsn).To(Equal("postgres://env/x"))
	})

	It("lets BOETEA_POSTGRES_DSN win over POSTGRES_DSN and the file", func() {
		setenv("POSTGRES_DSN", "postgres://pg/x")
		setenv("BOETEA_POSTGRES_DSN", "postgres://boetea/x")

		cfg, err := Load(writeTempConfig(`{"store": {"postgres": {"dsn": "postgres://file/x"}}}`))
		Expect(err).NotTo(HaveOccurred())

		dsn, err := cfg.PostgresDSN()
		Expect(err).NotTo(HaveOccurred())
		Expect(dsn).To(Equal("postgres://boetea/x"))
	})

	It("expands ${ENV} placeholders in DSNs", func() {
		setenv("PGHOST_X", "dbhost")

		cfg, err := Load(writeTempConfig(`{"store": {"backend": "postgres",
			"postgres": {"dsn": "postgres://u:p@${PGHOST_X}/db"}}}`))
		Expect(err).NotTo(HaveOccurred())

		dsn, err := cfg.PostgresDSN()
		Expect(err).NotTo(HaveOccurred())
		Expect(dsn).To(Equal("postgres://u:p@dbhost/db"))
	})
})
