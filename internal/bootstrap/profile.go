package bootstrap

// profile is one version of how the state bucket is configured. A profile is
// recorded on the bucket as the tag rdk:state-profile = <name>@<version>, so
// an rdk that finds a newer version than it knows can leave the bucket alone,
// and an older bucket can be upgraded. Versions are only ever added. What a
// version promises is the whole account template, not just these fragments, so
// a test pins a hash of the rendered template: any change to it needs a new
// version.
type profile struct {
	Name    string
	Version string
	// Properties is the bucket's profile-controlled properties, as YAML
	// indented to sit under the bucket's Properties.
	Properties string
	// Policy is the bucket policy's document, as YAML indented to sit under
	// the policy's Properties.
	Policy string
}

// profiles lists every version of every profile this rdk knows, oldest first.
// The last of a name is the one that is rendered.
var profiles = []profile{
	{
		Name:    "standard",
		Version: "1",
		Properties: `      VersioningConfiguration:
        Status: Enabled
      BucketEncryption:
        ServerSideEncryptionConfiguration:
          - ServerSideEncryptionByDefault:
              SSEAlgorithm: AES256
      PublicAccessBlockConfiguration:
        BlockPublicAcls: true
        BlockPublicPolicy: true
        IgnorePublicAcls: true
        RestrictPublicBuckets: true
      LifecycleConfiguration:
        Rules:
          - Id: expire-noncurrent-versions
            Status: Enabled
            NoncurrentVersionExpiration:
              NoncurrentDays: 90
      Tags:
        - Key: rdk:state-profile
          Value: standard@1
`,
		// The second statement is the guard against one project's roles
		// writing another's state, and one environment's another's. IAM
		// cannot say "every object but these" in a role's own policy without
		// also denying every other bucket, so it is here, where NotResource
		// is confined to this bucket. It applies to any principal carrying
		// the rdk:project tag (the roles stack tags its roles), and exempts
		// that project's and environment's own prefix, written as policy
		// variables. A principal with a project tag but no environment tag
		// matches no allowed path, so it cannot write at all, which is safe.
		// "${!" is CloudFormation's escape for a literal "${" in Fn::Sub.
		Policy: `        Version: "2012-10-17"
        Statement:
          - Sid: DenyInsecureTransport
            Effect: Deny
            Principal: "*"
            Action: s3:*
            Resource:
              - !Sub arn:${AWS::Partition}:s3:::${StateBucket}
              - !Sub arn:${AWS::Partition}:s3:::${StateBucket}/*
            Condition:
              Bool:
                aws:SecureTransport: "false"
          - Sid: DenyWritesOutsideOwnProjectAndEnvironment
            Effect: Deny
            Principal: "*"
            Action:
              - s3:PutObject
              - s3:DeleteObject
              - s3:DeleteObjectVersion
            NotResource: !Sub arn:${AWS::Partition}:s3:::${StateBucket}/${!aws:PrincipalTag/rdk:project}/${!aws:PrincipalTag/rdk:environment}/*
            Condition:
              "Null":
                aws:PrincipalTag/rdk:project: "false"
`,
	},
}

// latest returns the newest version of the named profile.
func latest(name string) (profile, bool) {
	var found profile
	ok := false
	for _, p := range profiles {
		if p.Name == name {
			found, ok = p, true
		}
	}
	return found, ok
}
