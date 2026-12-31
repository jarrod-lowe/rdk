# A vector bucket

**Status:** approved on 30 December 2026 (DD-67), built, and tested in AWS.

`kind: vector-bucket` makes an Amazon S3 Vectors bucket, for searches by meaning. Functions make the indexes in it.

```yaml
kind: vector-bucket
name: search
description: Finds notes by their meaning
```

There are no other fields. The bucket has S3's own encryption, rdk's usual tags, and the name `<project>-<environment>-<name>`. That name has to be
free in the account and Region only.

## Connections

```yaml
connections:
  search:
    - { profile: make-indexes, index: "notes-*" }
    - { profile: fill, index: "notes-*" }
```

| Profile | Actions of `s3vectors` | On |
| --- | --- | --- |
| `search` | `QueryVectors`, `GetVectors`, `ListVectors`, `GetIndex` | indexes |
| `fill` | `PutVectors`, `DeleteVectors`, `GetIndex` | indexes |
| `make-indexes` | `CreateIndex`, `UpdateMetadataConfiguration`, `GetIndex` | indexes |
| `delete-indexes` | `DeleteIndex`, `GetIndex` | indexes |
| `list-indexes` | `ListIndexes` | the bucket |

- **`profile` has no default.** A refusal lists the five.
- **`index`** is a whole name, or the start of some and a `*`. Without it, a profile is for every index. It works in `limits`, as `index: "${user}"`.
- **Refused:** `index` with `list-indexes` (`connection-index-refused`), and `list-indexes` in a limit (`limit-target-cannot-narrow`).
- The function gets `<NAME>_VECTOR_BUCKET_NAME` and `<NAME>_VECTOR_BUCKET_ARN`.

## Roles

| Who | May do | To what |
| --- | --- | --- |
| Both deploy roles | `GetVectorBucket`, `ListTagsForResource` | the environment's buckets, by name and tags |
| The apply role | `CreateVectorBucket`, `DeleteVectorBucket`, `TagResource`, `UntagResource` | the same |
| A function, at most (the boundary) | the actions of the five profiles | the environment's buckets and their indexes, by the tags of the bucket |

An ARN pattern for buckets that ends in `*` covers their indexes too. So the apply role has no action on an index, and no wildcard. Its tags hold it as well: an index that a function
made has none.

## What Terraform does

It makes, tags and deletes the bucket, and never looks at an index. AWS refuses to delete a bucket that has one, so the deployment fails and nothing is lost. The plan in a pull
request warns of a bucket that would be deleted or replaced.

## What the live test showed

On 31 December 2026, with the real deploy roles and two environments:

- The bucket is made with the tags in the request. A new description changes only its tags.
- Each profile can do what it says, and is refused what the others may. So is another environment's bucket, by the boundary alone too.
- A new index has text search, and searches by vector, with a filter, and by text find what they should.
- An index with tags is refused.
- `index: "acct-*"` refuses other names, and `limits` hold a caller to one index.
- Two plans in each environment were empty after functions made indexes.
- The apply role is refused a search and the deletion of an index. Its destroy failed while the bucket had an index, which kept its vectors, and worked once a function had deleted it.
- A permission that was taken away still worked now and then for about seven minutes.
