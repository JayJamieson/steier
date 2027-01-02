// expect: location is a replace prop and differs from what is live, so a replace follows the adoption of assets. logs matches what is live once its keys are in the program's order, so it is an adoption alone.
const fake = steier.provider("./fake")
fake.s3.Bucket("assets", { name: "assets", location: "us" }, { adopt: "bucket-7" })
fake.s3.Bucket("logs", { name: "logs", location: "eu", tags: ["b", "a"] }, { adopt: "bucket-8" })
