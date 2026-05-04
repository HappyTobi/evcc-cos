# Evcc-cos

The evcc charger on steroids project is a http server that provides an API to control the evcc charger.
The idea is to provide a simple and easy to use API to control different chargers with the same http api interface.
Evcc have the most common chargers supported and this project will cover chargers that are not supported by evcc or have custom features that are not supported by evcc.

The first charger that is supported by this project is the WARP charger from Thinkerforge.
The custom integration is covering an automatically user to car detection, so that the charger can be used by multiple users without the need to manually select the user.

The project also provides a web interface to control the the settings of each charger that is supported.
 - The settings that can be controlled are:
   - Enable/disable the charger
   - Set the maximum current for the charger
   - View the status of the charger and the connected car
   - Add new car to user mapping for the automatic user to car detection
   - Add an image of the car to be displayed in the web interface when the car is connected to the charger

The backend must be call the evcc api to get the status of the chargers and the connected cars, to be able to pick the right user and car for each charger.



## Tech stack in use

### Backend

- Golang is used for the backend development
- The backend is responsible for managing the chargers and providing the API to control them
- The configuration of the chargers is stored in a yaml file and loaded at startup. The configuration can be reloaded without restarting the server.
- The api should be available at the /api/evcc/ endpoint and all requests should be accept GET requests with query parameters.
  - Ther must be 4 api endpoints:
    - /api/evcc/status
    - /api/evcc/enabled
    - /api/evcc/enable
    - /api/evcc/maxcurrent

### Frontend

- React is used for the frontend development
- TypeScript is the language of choice for the frontend development
- The frontend is responsible for providing a web interface to control the chargers and view the status of the chargers.
- The frontend is built using React Router for routing.
- The frontend is built using Tailwind CSS for styling.

### Testing

- Each functionality is tested with unit tests and integration tests. The tests can be run using the `make test` command.

### Running the project
- The project can be run using Docker.


## Project structure

- server/ : The main code of the backend server
  - charger/ : the implementation of the different chargers and their features
  - routes/ : API endpoints organized by resource
  - utils/ : Utility functions and helpers, including database calls
- client/ : Frontend code
  - src/components/ : Reusable react components
  - src/layouts/ : React layout templates
  - src/pages/ : React pages and routes
  - src/styles/ : CSS stylesheets
- scripts/ : Development, deployment and testing scripts
- docs/ : Project documentation to be kept in sync at all times


## Resources
- [evcc documentation](https://evcc.io/)
- [Thinkerforge WARP charger documentation](https://thinkerforge.com/warp/)
- [Thinkerforge WARP charger api documentation](https://docs.warp-charger.com/en/docs/api_reference)
- [WARP CLI tool](https://github.com/HappyTobi/warp)
- [Golang documentation](https://golang.org/doc/)
- [React documentation](https://reactjs.org/docs/getting-started.html)
- [TypeScript documentation](https://www.typescriptlang.org/docs/)
- [Tailwind CSS documentation](https://tailwindcss.com/docs)
- [Docker documentation](https://docs.docker.com/)
- [Color palette](https://github.com/dracula/dracula-theme/blob/main/README.md)