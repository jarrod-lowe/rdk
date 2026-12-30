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
}
