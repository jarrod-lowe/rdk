- **Projects in one AWS account can find each other's entry points, and an administrator has to run `bootstrap.sh` again in every account**, whether or not you use this. Until then every apply stops before it changes anything, and a plan warns. Nothing else that is deployed changes.

  A new kind of file, `kind: published-addresses`, publishes outputs of a module of your own, such as a URL and an ARN, as plain text in SSM Parameter Store. Another, `kind: external-addresses`, reads what another project published in the environment with the same name. A function that connects to it gets each address in a variable. One that is not published yet is empty, and the plan and the deployment warn. That lets a project find an address, and not call it. The README has examples.

  Both projects need the same naming policy. No project can be called `published` any more: `rdk apply` refuses it.
