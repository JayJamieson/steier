// expect: LOAD ERROR E_IMPORT at steier.js:4: the project has no network.js.
const fake = steier.provider("./fake")

import { cidr } from "./network.js"
const bucket = fake.s3.Bucket("assets", {})
