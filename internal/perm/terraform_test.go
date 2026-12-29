package perm

import "testing"

func TestAPolicyAsTerraform(t *testing.T) {
	s := goodAccess(t,
		allow("dynamodb:Query", `["${outputs.table_arn}", "${outputs.table_arn}/index/*"]`),
		allow("s3:GetObject", `"arn:${partition}:s3:::${prefix}-x/${project}/${environment}/${aws:userid}/${$}{x}/%{y}"`, `Condition: {StringLike: {"aws:PrincipalTag/team": "x\\y\"z${*}"}}`),
		allow("sns:Publish", `"arn:aws:sns:${region}:${account}:x"`),
		allow("ssm:GetParameter", `"arn:aws:ssm:${region}:${account}:parameter${parameter_path}x"`))
	out, err := ConsumerPolicy(s)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Terraform(out, "news", "acme")
	if err != nil {
		t.Fatal(err)
	}
	want := `jsonencode({"Version"="2012-10-17","Statement"=[` +
		`{"Sid"="` + out[0].Sid + `","Effect"="Allow","Action"="dynamodb:Query","Resource"=["${module.news.table_arn}","${module.news.table_arn}/index/*"]},` +
		`{"Sid"="` + out[1].Sid + `","Effect"="Allow","Action"="s3:GetObject","Resource"="arn:${data.aws_partition.current.partition}:s3:::acme-${var.environment.name}-x/acme/${var.environment.name}/$${aws:userid}/$${$}{x}/%%{y}","Condition"={"StringLike"={"aws:PrincipalTag/team"="x\\y\"z$${*}"}}},` +
		`{"Sid"="` + out[2].Sid + `","Effect"="Allow","Action"="sns:Publish","Resource"="arn:aws:sns:${var.deployment.region}:${var.deployment.account}:x"},` +
		`{"Sid"="` + out[3].Sid + `","Effect"="Allow","Action"="ssm:GetParameter","Resource"="arn:aws:ssm:${var.deployment.region}:${var.deployment.account}:parameter${var.roles.parameter_path}x"}]})`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if _, err := Terraform(out, "news", ""); err == nil {
		t.Error("a name is made with no project")
	}
}
