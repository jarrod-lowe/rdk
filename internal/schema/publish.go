package schema

// PublishedApp is a web app that the pipeline publishes to a bucket after a deployment, as
// publish.sh reads it in environments.json (DD-59). Everything in it is the same in every
// environment.
type PublishedApp struct {
	// Name is the definition's, and so where its build is: .rdk/typescript/<name>/.
	Name string `json:"name"`
	// Bucket is the name of the bucket's definition, and not of the bucket in AWS.
	Bucket string `json:"bucket"`
	// KeepOldFilesDays is how long a file stays after a newer version replaced it.
	KeepOldFilesDays int `json:"keep_old_files_days"`
	// Settings is nil for an app that has none.
	Settings *AppSettings `json:"settings,omitempty"`
}

// BrowserTests is a definition of tests in a browser, as browser-tests.sh reads it in
// environments.json (DD-63).
type BrowserTests struct {
	// Name is the definition's, and so where its tests are: browser-tests/<name>/.
	Name string `json:"name"`
	// App is the published app that the site serves. The tests reach the addresses that its
	// settings may have. It is empty for a site with files of another kind.
	App string `json:"app,omitempty"`
	// Login says that the tests can log in, with a test login that Terraform's output names.
	Login bool `json:"login,omitempty"`
}

// AppSettings is where the settings of an app are, and which addresses may be in them, by type of
// environment. DefaultType is for each type that is not there.
type AppSettings struct {
	Source           map[string]string   `json:"source"`
	AllowedAddresses map[string][]string `json:"allowed_addresses"`
}
